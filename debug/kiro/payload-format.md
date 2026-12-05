# Analisis Format Payload Chat Completion & TLS Kiro CLI

Dokumen ini merangkum hasil bedah lalu lintas jaringan dari capture `debug/kiro/traffic.mitm` (`debug/kiro/traffic.txt`) serta inspeksi internal binary `/home/akhsaul/.local/bin/kiro-cli`.

---

## 1. Protokol & Endpoint Transport

Kiro CLI tidak menggunakan REST API konvensional (OpenAI `/v1/chat/completions` atau Anthropic `/v1/messages`), melainkan protokol RPC **AWS CodeWhisperer Streaming Service / Amazon Q**:

* **Endpoint**: `POST https://runtime.us-east-1.kiro.dev/`
* **HTTP Headers Utama**:
  ```http
  POST / HTTP/1.1
  Host: runtime.us-east-1.kiro.dev
  content-type: application/x-amz-json-1.0
  x-amz-target: AmazonCodeWhispererStreamingService.GenerateAssistantResponse
  authorization: Bearer aoaAAAA...
  x-amzn-codewhisperer-optout: false
  x-amzn-kiro-attempt: 1;max=3
  x-amzn-kiro-fallback: 0;max=0
  user-agent: aws-sdk-rust/1.6.0 ua/2.1 api/codewhispererstreaming/0.1.19636 os/linux lang/rust/1.94.1 md/appVersion-3.5.0 app/AmazonQ-For-CLI
  x-amz-user-agent: aws-sdk-rust/1.6.0 ua/2.1 api/codewhispererstreaming/0.1.19636 os/linux lang/rust/1.94.1 m/F app/AmazonQ-For-CLI
  ```
* **Format Response**: **AWS Event Stream** biner (`application/vnd.amazon.eventstream`) yang mengalirkan event-event:
  * `initial-response`: inisialisasi sesi percakapan.
  * `assistantResponseEvent`: potongan teks token streaming (`{"content": "..."}`).
  * `metadataEvent`: stop reason (`{"stopReason": "END_TURN"}`).
  * `contextUsageEvent`: persentase utilisasi context window (`{"contextUsagePercentage": 4.39}`).
  * `meteringEvent`: biaya kredit AWS (`{"unit": "credit", "usage": 0.0508}`).

---

## 2. Struktur Root Request Payload

```json
{
  "conversationState": {
    "conversationId": "c96a0fd0-826c-43b1-8158-059b196b51d8",
    "chatTriggerType": "MANUAL",
    "agentTaskType": "vibe",
    "history": [ ... ],
    "currentMessage": { ... }
  },
  "profileArn": "arn:aws:codewhisperer:us-east-1:699475941385:profile/EHGA3GRVQMUK",
  "additionalModelRequestFields": {
    "output_config": {
      "effort": "low"
    },
    "thinking": {
      "type": "disabled"
    }
  }
}
```

* `profileArn`: Diambil dari ARN profil pengguna Kiro (misalnya yang didapatkan saat `GetUsageLimits`).
* `chatTriggerType`: `"MANUAL"` (interaksi CLI user) atau `"AUTO"`.
* `agentTaskType`: `"vibe"`, `"cli"`, dsb.
* `additionalModelRequestFields`: Parameter khusus model upstream (effort reasoning, parameter thinking Anthropic, dll.).

---

## 3. Format System Prompt & Context Injection (Synthetic First Turn)

API CodeWhisperer **tidak memiliki field atau role `"system"` tersendiri**. Kiro CLI menginjeksi system prompt, instruksi agent, dan context repository ke dalam **synthetic first turn (riwayat percakapan buatan)** di dalam array `history`:

### A. Turn 1 — Pesan User Tiruan (`history[0].userInputMessage`)
```json
{
  "userInputMessage": {
    "origin": "KIRO_CLI",
    "content": "--- CONTEXT ENTRY BEGIN ---\n[/mnt/ssdbtrfs/projects/bifrost/AGENTS.md]\n# AGENTS.md — Bifrost AI Gateway\n...\n--- CONTEXT ENTRY END ---\n\n--- CONTEXT ENTRY BEGIN ---\n[/mnt/ssdbtrfs/projects/bifrost/README.md]\n...\n--- CONTEXT ENTRY END ---\n\nFollow this instruction: # Kiro CLI Default Agent\n\nYou are the default Kiro CLI agent, bringing the power of AI-assisted development directly to the user's terminal. You help with coding tasks, system operations, AWS management, and development workflows.\n\nThe current model is claude-haiku-5.5.\n"
  }
}
```

### B. Turn 2 — Pengakuan Asisten Tiruan (`history[1].assistantResponseMessage`)
```json
{
  "assistantResponseMessage": {
    "content": "I will fully incorporate this information when generating my responses, and explicitly acknowledge relevant parts of the summary when answering questions."
  }
}
```

> **Tujuan Arsitektur**: Dengan teknik *Synthetic First Turn* ini, LLM diinstruksikan seolah-olah instruksi agent dan file konteks sudah disepakati pada putaran sebelumnya.

---

## 4. Format User Input (`conversationState.currentMessage`)

Pesan aktif pengguna dikirim pada objek `currentMessage.userInputMessage`. Pesan tidak berupa teks polos, melainkan menggunakan delimiter khusus serta menyertakan metadata environment dan skema tools:

```json
{
  "currentMessage": {
    "userInputMessage": {
      "content": "--- CONTEXT ENTRY BEGIN ---\nCurrent time: Friday, 2026-11-20T06:40:16.646+07:00\n--- CONTEXT ENTRY END ---\n\n--- USER MESSAGE BEGIN ---\nhello\n--- USER MESSAGE END ---",
      "origin": "KIRO_CLI",
      "modelId": "claude-haiku-5.5",
      "userInputMessageContext": {
        "envState": {
          "operatingSystem": "linux",
          "currentWorkingDirectory": "/mnt/ssdbtrfs/projects/bifrost"
        },
        "tools": [
          {
            "name": "read",
            "description": "Tool for reading files, directories and images...",
            "toolSpecification": {
              "inputSchema": {
                "json": {
                  "type": "object",
                  "required": ["operations"],
                  "properties": {
                    "operations": {
                      "type": "array",
                      "items": { ... }
                    }
                  }
                }
              }
            }
          }
        ]
      }
    }
  }
}
```

### Poin Kunci User Input:
1. **Delimiter Isi Pesan**:
   * Context dinamis (waktu, env info) dibungkus `--- CONTEXT ENTRY BEGIN --- ... --- CONTEXT ENTRY END ---`.
   * Input teks asli user dibungkus `--- USER MESSAGE BEGIN --- ... --- USER MESSAGE END ---`.
2. **`userInputMessageContext.envState`**: Informasi lingkungan eksekusi klien CLI (`operatingSystem`, `currentWorkingDirectory`).
3. **`userInputMessageContext.tools`**: Definisi tool calling menggunakan spesifikasi AWS (`toolSpecification.inputSchema.json`).

---

## 5. Analisis TLS ClientHello & Network Stack

### Pertanyaan: *Apakah `kiro-cli` memakai TLS ClientHello custom?*
### **Jawaban: TIDAK.**

Investigasi biner `/home/akhsaul/.local/bin/kiro-cli` dan traffic dump `traffic.mitm`:

1. **Komposisi TLS Stack**:
   * Bahasa: **Rust** (static binary).
   * HTTP Client: `aws-smithy-runtime` & `aws-smithy-http-client` (bawaan resmi AWS SDK for Rust).
   * TLS Library: **`rustls 0.23.46`** + **`tokio-rustls 0.26.4`**.
   * Cryptographic Provider: **`aws-lc-rs 1.18.1`** (bukan OpenSSL atau BoringSSL custom).
2. **Tidak Ada Evasion / JA3/JA4 Spoofing**:
   * Tidak ditemukan library peniru browser seperti `uTLS`, `curl-impersonate`, atau manipulasi urutan cipher extension.
   * ClientHello yang dikirimkan adalah ClientHello standar TLS 1.3 bawaan `rustls` + `aws-lc-rs`:
     * Protokol: `TLSv1.3`
     * Cipher suite standar: `TLS_AES_256_GCM_SHA384`, `TLS_CHACHA20_POLY1305_SHA256`, `TLS_AES_128_GCM_SHA256`.
     * ALPN: `http/1.1` (atau kosong).
3. **Bukti Intersepsi MITM**:
   * `mitmproxy` mampu mengintersepsi, mendekripsi, dan meneruskan seluruh request `kiro-cli` secara transparan tanpa certificate pinning bypass khusus, membuktikan `kiro-cli` menggunakan verifikasi CA standar sistem operasi.
