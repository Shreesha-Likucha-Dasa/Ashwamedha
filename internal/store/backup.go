package store

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExportDataDir writes a compressed .tar.gz archive of the entire self-contained data directory.
func ExportDataDir(dataDir string, w io.Writer) error {
	absRoot, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	return filepath.Walk(absRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil || rel == "." {
			return err
		}
		// Skip ephemeral SQLite WAL/SHM after checkpoint and temp files.
		name := filepath.Base(path)
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, "-shm") || strings.HasSuffix(name, "-wal") {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}

// ImportDataDir safely extracts a .tar.gz backup archive into dataDir with path-traversal protection.
func ImportDataDir(dataDir string, r io.Reader) error {
	absRoot, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return err
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("invalid gzip backup: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	const maxFileBytes = 250 * 1024 * 1024
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read backup archive: %w", err)
		}
		clean := filepath.Clean(filepath.FromSlash(hdr.Name))
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return fmt.Errorf("unsafe archive path rejected: %q", hdr.Name)
		}
		target := filepath.Join(absRoot, clean)
		if !strings.HasPrefix(target, absRoot+string(os.PathSeparator)) {
			return fmt.Errorf("archive path escapes data dir: %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			perm := os.FileMode(hdr.Mode) & 0o666
			if perm == 0 {
				perm = 0o600
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, maxFileBytes)); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}
