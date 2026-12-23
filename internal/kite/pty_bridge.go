package kite

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
)

var ansiRegexp = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)

// ptyClientMsg is sent by the browser modal (Guided Form or xterm.js fallback).
type ptyClientMsg struct {
	Type  string `json:"type"` // input, answer, resize
	Field string `json:"field,omitempty"`
	Data  string `json:"data,omitempty"`
	Value string `json:"value,omitempty"`
	Cols  uint16 `json:"cols,omitempty"`
	Rows  uint16 `json:"rows,omitempty"`
}

// ptyServerMsg is sent to the browser modal. Credentials are NEVER echoed or logged.
type ptyServerMsg struct {
	Type    string `json:"type"` // status, prompt, output, done, error
	Field   string `json:"field,omitempty"`
	Label   string `json:"label,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
	Data    string `json:"data,omitempty"`
	Success bool   `json:"success,omitempty"`
}

// ServeAuthLoginPTY bridges a WebSocket to `kite auth login` inside a real PTY.
// Passwords and 2FA codes are piped directly to the PTY fd and NEVER logged or stored by KiteEdge.
func (c *Client) ServeAuthLoginPTY(conn *websocket.Conn, userID string, onComplete func()) {
	defer conn.Close()

	var writeMu sync.Mutex
	send := func(msg ptyServerMsg) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.WriteJSON(msg)
	}

	if !c.BinaryExists() {
		send(ptyServerMsg{
			Type:  "error",
			Label: fmt.Sprintf("Kite CLI binary not found at %s. Run scripts/run-local.sh or scripts/deploy-android.sh to install it.", c.binaryPath),
		})
		return
	}

	args := []string{"auth", "login"}
	if uid := strings.TrimSpace(userID); uid != "" {
		args = append(args, uid)
	}

	cmd := exec.Command(c.binaryPath, args...)
	cmd.Env = append(c.Env(), "TERM=xterm-256color")

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		send(ptyServerMsg{Type: "error", Label: fmt.Sprintf("Failed to launch login PTY: %v", err)})
		return
	}
	defer func() {
		_ = ptmx.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_, _ = cmd.Process.Wait()
	}()

	send(ptyServerMsg{Type: "status", Label: "Started interactive Kite CLI login session."})

	done := make(chan struct{})
	var promptMu sync.Mutex
	var lastPrompt string
	var accBuf strings.Builder

	go func() {
		buf := make([]byte, 2048)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				send(ptyServerMsg{Type: "output", Data: chunk})

				clean := ansiRegexp.ReplaceAllString(chunk, "")
				var sendPrompt *ptyServerMsg
				promptMu.Lock()
				accBuf.WriteString(clean)
				if accBuf.Len() > 1024 {
					s := accBuf.String()
					accBuf.Reset()
					accBuf.WriteString(s[len(s)-512:])
				}
				if field, label, secret := detectPrompt(accBuf.String()); field != "" && field != lastPrompt {
					lastPrompt = field
					sendPrompt = &ptyServerMsg{
						Type:   "prompt",
						Field:  field,
						Label:  label,
						Secret: secret,
					}
				}
				promptMu.Unlock()

				if sendPrompt != nil {
					send(*sendPrompt)
				}
			}
			if err != nil {
				if err != io.EOF {
					// PTY closed naturally after process exit on Linux returns EIO.
				}
				break
			}
		}
		close(done)
	}()

	wsDone := make(chan struct{})
	go func() {
		defer close(wsDone)
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg ptyClientMsg
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			switch msg.Type {
			case "resize":
				if msg.Cols > 0 && msg.Rows > 0 {
					_ = pty.Setsize(ptmx, &pty.Winsize{Cols: msg.Cols, Rows: msg.Rows})
				}
			case "input":
				_, _ = ptmx.Write([]byte(msg.Data))
			case "answer":
				// Directly write to PTY and drop reference immediately. Never log msg.Value.
				_, _ = ptmx.Write([]byte(msg.Value + "\r"))
				msg.Value = ""
				promptMu.Lock()
				lastPrompt = ""
				accBuf.Reset()
				promptMu.Unlock()
			}
		}
	}()

	waitErrCh := make(chan error, 1)
	go func() {
		waitErrCh <- cmd.Wait()
	}()

	select {
	case <-wsDone:
		return
	case err := <-waitErrCh:
		<-done
		if err == nil {
			c.ClearSessionExpired()
			send(ptyServerMsg{Type: "done", Success: true, Label: "Login successful! Session token saved to kite_config.json."})
			if onComplete != nil {
				onComplete()
			}
		} else {
			send(ptyServerMsg{Type: "done", Success: false, Label: "Login ended without completing. Check details in Terminal Fallback."})
		}
	}
}

func detectPrompt(text string) (field, label string, secret bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n")
	tail := ""
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t != "" {
			tail = t
			break
		}
	}
	lower := strings.ToLower(tail)
	// Never mistake authentication errors or status lines for interactive input prompts.
	for _, reject := range []string{
		"invalid ", "incorrect ", "error:", "failed", "wrong ", "expired",
		"denied", "unable to", "not found", "timeout", "dns error", "connection refused",
	} {
		if strings.Contains(lower, reject) {
			return "", "", false
		}
	}
	if !strings.Contains(tail, ":") && !strings.Contains(tail, "?") && !strings.HasSuffix(tail, ">") {
		return "", "", false
	}
	switch {
	case strings.Contains(lower, "user id") || strings.Contains(lower, "user_id") || strings.Contains(lower, "client id"):
		return "user_id", tail, false
	case strings.Contains(lower, "password"):
		return "password", tail, true
	case strings.Contains(lower, "method") || strings.Contains(lower, "verification method") || strings.Contains(lower, "2fa method"):
		return "method", tail, false
	case strings.Contains(lower, "totp") || strings.Contains(lower, "otp") || strings.Contains(lower, "2fa") || strings.Contains(lower, "verification code") || strings.Contains(lower, "app code"):
		return "otp", tail, true
	default:
		return "", "", false
	}
}
