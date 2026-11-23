# description
this document explain how the gateway works, limitation, bug/issues, etc. it doesn't explain about opencode-cli agent harness!



## Known Issues at 6-november-2026
- opencode change endpoint to `https://opencode.ai/inference` , it was using `https://opencode.ai/zen` .
- opencode using custom TLS ClientHello which different than general TLS like openSSL (which used by curl).
- opencode server will not refuse request but it will return message "Free limit reached" but actually NO! thats false positive, this is caused by different TLS and opencode server using Cloudflare protection at level TLS.
- opencode need string "<env>Working directory: ?</env>" to be included in system prompt.
- opencode only need tools `read`, it was 3 tools which is `edit`, `read`, `shell`.


## Known Limitation
- since opencode zen never translate format request to another supported format for AI then bifrost need parameter "supported_endpoints" in datasheet model-parameters to detect what format should be used.
- opencode zen free tier require to have tools with names (edit, read, shell), otherwise the server will refuse.
- opencode zen free tier require to have headers "x-opencode-client", "x-opencode-project", "x-opencode-session", "x-session-affinity", "x-session-id", "traceparent", "b3", "user-agent". read more how to generate id, project id, b3, traceparent at file opencode-generate-headers.md .
- opencode zen free tier require a system prompt to be non-empty string, default to "You are helpfull assistant".
- currently bifrost prioritize model name as detection method to determine which endpoint would be used, if it's "gemini" then use gemini format, otherwise bifrost trying to guess by hit /v1/chat/completions then fallback to /v1/responses then fallback to /v1/messages. MAYBE WE HAVE TO STICK ON datasheet model-parameters rather trying to guessing to REDUCE DELAY, BUT HOW TO MAKE USER KNOW WHEN USER TRY TO USE NEW MODEL WHICH NOT ALREADY ADDED IN datasheet?.
- opencode zen free tier requires function tools with names (edit, read, shell or at least read) on all requests, including title generation; without tools or with an empty tools array, opencode returns a false-positive "Free limit reached" error.


## Already fixed
- some models only support specific endpoint like /v1/responses or /v1/chat/completions, opencode zen server never translate request with format for /v1/chat/completions into format /v1/responses.
- always carry function tools with names (edit, read, shell) to make prevent opencode server returning error/failed, also overwritten by client/agent when they are already define same function names.
- always carry required headers, also overwritten by client/agent when they sent same headers.
- always carry default system prompt "You are helpfull assistant", also overwritten by client/agent when they sent system prompt (detect from message.role=system or instructions or etc, AI format request aware).
- always ensure function tools (edit, read, shell) even when system prompt is a title generator, avoiding false-positive FreeUsageLimitError from opencode.

