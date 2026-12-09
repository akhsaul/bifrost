package server

import (
	"context"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/core/search"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/handlers"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
)

// InitializeSearch builds the Search manager from the config store, wires it to the Bifrost
// client as both the LLMInvoker (for LLM-backed search providers) and the WebSearchExecutor
// (for rule-driven web_search routing), attaches live governance usage status for CEL rules,
// and initializes SearchHandler.
func (s *BifrostHTTPServer) InitializeSearch(ctx context.Context) {
	if s.SearchHandler != nil || s.Config == nil {
		return
	}
	var store search.Store
	if s.Config.ConfigStore != nil {
		store, _ = s.Config.ConfigStore.(configstore.SearchStore)
	}
	manager := search.NewManager(store, s.Client, logger)
	if govPlugin, err := lib.FindPluginAs[*governance.GovernancePlugin](s.Config, governance.PluginName); err == nil && govPlugin != nil {
		manager.SetUsageStatusProvider(func(bfCtx *schemas.BifrostContext, provider schemas.ModelProvider, model string) (float64, float64) {
			status := govPlugin.GetBudgetAndRateLimitStatus(bfCtx, provider, model, nil, nil, nil)
			if status == nil {
				return 0, 0
			}
			return status.BudgetPercentUsed, status.RateLimitTokenPercentUsed
		})
	}
	if err := manager.Reload(ctx); err != nil {
		logger.Warn("failed to load search configuration: %v", err)
	}
	if s.Client != nil {
		s.Client.SetWebSearchExecutor(manager)
	}
	s.SearchHandler = handlers.NewSearchHandler(manager, s.Config)
}
