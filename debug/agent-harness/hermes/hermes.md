# all about agent `hermes`
Sometime we need to detect which agent will goes to our gateway, so we need to document agent behavior. this guide doesn't explain specific AI model or how to bypass gateway limitation.



## agent always sent this headers
 --header 'authorization: Bearer $API_KEY' \
 --header 'http-referer: https://hermes-agent.nousresearch.com' \
 --header 'user-agent: OpenAI/Python 2.24.0' \
 --header 'x-openrouter-cache: true' \
 --header 'x-openrouter-cache-ttl: 300' \
 --header 'x-openrouter-categories: productivity,cli-agent' \
 --header 'x-stainless-arch: x64' \
 --header 'x-stainless-async: false' \
 --header 'x-stainless-lang: python' \
 --header 'x-stainless-os: Linux' \
 --header 'x-stainless-package-version: 2.24.0' \
 --header 'x-stainless-read-timeout: 300.0' \
 --header 'x-stainless-retry-count: 0' \
 --header 'x-stainless-runtime: CPython' \
 --header 'x-stainless-runtime-version: 3.14.7' \
 --header 'x-title: Hermes Agent' 



## agent always sent this body
look at file payload-chat-completions.json

### pattern system prompt
anda bisa melihat pattern system prompt yang dikirim oleh hermes agent di file pattern-system-prompt.md dan file system-prompt-static.json berisi system prompt yang sudah dihapus dari beberapa bagian seperti context current working directory.