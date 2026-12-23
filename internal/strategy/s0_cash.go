package strategy

import (
	"kite-edge/internal/models"
)

// S0Cash stands aside, blocking all new entries while managing/tightening existing open legs.
type S0Cash struct{}

func NewS0Cash() *S0Cash { return &S0Cash{} }

func (s *S0Cash) ID() models.StrategyID { return models.StrategyS0 }
func (s *S0Cash) Name() string          { return "Cash / Stand Aside" }

func (s *S0Cash) Evaluate(ctx EvalContext) []models.OrderIntent {
	// Never open new positions in S0. Only enforce exits on any lingering legs.
	return checkCommonExits(ctx, ctx.OpenLegs)
}
