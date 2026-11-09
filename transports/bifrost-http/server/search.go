package server

import (
	"context"

	"github.com/maximhq/bifrost/core/search"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/handlers"
)

// InitializeSearch builds the Search manager from the config store, wires it to the Bifrost
// client as both the LLMInvoker (for LLM-backed search providers) and the WebSearchExecutor
// (for server-side web_search tool execution), and initializes SearchHandler.
func (s *BifrostHTTPServer) InitializeSearch(ctx context.Context) {
	if s.SearchHandler != nil || s.Config == nil {
		return
	}
	var store search.Store
	if s.Config.ConfigStore != nil {
		store, _ = s.Config.ConfigStore.(configstore.SearchStore)
	}
	manager := search.NewManager(store, s.Client, logger)
	if err := manager.Reload(ctx); err != nil {
		logger.Warn("failed to load search configuration: %v", err)
	}
	if s.Client != nil {
		s.Client.SetWebSearchExecutor(manager)
	}
	s.SearchHandler = handlers.NewSearchHandler(manager, s.Config)
}
