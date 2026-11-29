package proxy

// Shared Antigravity proxy scope, entry channel, disposition, status, and block action constants.
const (
	ProxyScopeAntigravity = "antigravity"

	EntryChannelInference    = "inference"
	EntryChannelChat         = "chat"
	EntryChannelPassthrough  = "passthrough"
	EntryChannelForwardProxy = "forward_proxy"

	DispositionRouted      = "routed"
	DispositionPassthrough = "passthrough"
	DispositionTunneled    = "tunneled"
	DispositionBlocked     = "blocked"
	DispositionError       = "error"

	LogStatusSuccess   = "success"
	LogStatusBlocked   = "blocked"
	LogStatusError     = "error"
	LogStatusCancelled = "cancelled"

	BlockAction403          = "block_403"
	BlockActionSilent200    = "silent_200"
	BlockActionSilent204    = "silent_204"
	BlockActionRefuseTunnel = "refuse_tunnel"
)
