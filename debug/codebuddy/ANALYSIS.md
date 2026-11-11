# Analisis Investigasi Bug CodeBuddy Channel Verification (Error 11128)

## 1. Ringkasan Masalah

Pada log `90606037-0a4e-4995-b8c4-ce532a4d2b42` (`/workspace/logs?selected_log=90606037-0a4e-4995-b8c4-ce532a4d2b42`), pemanggilan model `deepseek-v4.1-flash` via provider CodeBuddy menghasilkan error **HTTP 400 Bad Request** dari upstream CodeBuddy (`https://www.codebuddy.ai/v2/chat/completions`):

```json
{
  "code": 11128,
  "msg": "request illegal",
  "requestId": "3d5e2009-d880-459e-b973-e71ea5871b10",
  "displayMsg": {
    "zh-hant": "請求已被攔截，請重新傳送",
    "en": "Request blocked. Please send it again",
    "zh": "请求被拦截，请重新发送"
  },
  "displayTips": {
    "zh-hant": "本次呼叫未通過通路驗證，可能不是官方用戶端發出。請使用官方版本重新傳送。",
    "en": "This call failed channel verification, possibly because it was not sent from an official client. Please resend from the official client.",
    "zh": "这次调用没通过渠道校验，可能不是官方客户端发出的。请用官方版本重新发送。"
  },
  "actions": ["EDIT_INPUT", "SUBMIT_FEEDBACK"]
}
```

Pesan upstream mengindikasikan:
> *"This call failed channel verification, possibly because it was not sent from an official client. Please resend from the official client."*

---

## 2. Metodologi Investigasi

Investigasi dilakukan dengan 3 pendekatan:
1. **Analisis Artefak & Traffic MITM Proxy:**
   Memeriksa request traffic yang ditangkap pada `debug/codebuddy/README.md`, `captured_requests.jsonl`, dan `payload-chat.json`.
2. **Reverse Engineering CLI Resmi (`codebuddy-code`):**
   Menganalisis bundle JavaScript resmi `@tencent-ai/codebuddy-code/dist/codebuddy-headless.js` yang terpasang di sistem (`/mnt/data/SDK/pnpm-home/bin/codebuddy-code`).
3. **Live Differential Testing (A/B Testing):**
   Melakukan eliminasi header dan payload satu per satu langsung ke endpoint `https://www.codebuddy.ai/v2/chat/completions` menggunakan token OAuth aktif yang tersimpan di database.

---

## 3. Temuan Root Cause

### A. Missing Channel Verification Tracking Headers
Pada reverse engineering `@tencent-ai/codebuddy-code/dist/codebuddy-headless.js`, ditemukan logika pembentukan header berikut:
```javascript
ec[d8.CONVERSATION_MESSAGE_ID_HEADER] ||= (0, sJ.randomUUID)().replace(/-/g, "");
ec[d8.CONVERSATION_REQUEST_ID_HEADER] ||= ec[d8.CONVERSATION_MESSAGE_ID_HEADER];
eb[d8.CONVERSATION_ID_HEADER] = eI.id;
eb[d8.CONVERSATION_REQUEST_ID_HEADER] = eD || "";
eb[d8.CONVERSATION_MESSAGE_ID_HEADER] = eI.messageId;
eb[d8.REQUEST_ID_HEADER] = eI.messageId;
```

Di mana konstanta header bernilai:
- `CONVERSATION_REQUEST_ID_HEADER` = `"X-Conversation-Request-ID"`
- `CONVERSATION_MESSAGE_ID_HEADER` = `"X-Conversation-Message-ID"`
- `REQUEST_ID_HEADER` = `"X-Request-ID"`

Sebaliknya, pada implementasi Bifrost sebelumnya di `core/providers/codebuddy/headers.go`:
- `X-Conversation-Request-ID` **TIDAK ADA**
- `X-Conversation-Message-ID` **TIDAK ADA**
- `X-Request-ID` **TIDAK ADA**

### B. Hasil Live Test Eliminasi Header

| Kondisi Request | Status HTTP | Respons Upstream | Status |
| :--- | :---: | :--- | :---: |
| Default Bifrost (tanpa kedua header) | `400` | `{"code":11128,"msg":"request illegal"}` | ❌ Gagal |
| Hanya `X-Conversation-Request-ID` | `400` | `{"code":11128,"msg":"request illegal"}` | ❌ Gagal |
| Hanya `X-Conversation-Message-ID` | `400` | `{"code":11128,"msg":"request illegal"}` | ❌ Gagal |
| **Menyertakan kedua header** | **`200`** | `data: {"id":"...","choices":[{"delta":{"content":"..."}}]}` |  **Berhasil** |

### C. Temuan Tambahan: Aturan Strict Upstream pada Pesan Pertama (System Prompt)
Selama pengujian live, ditemukan bahwa selain validasi header, upstream CodeBuddy juga mewajibkan elemen pertama dalam array `messages` memiliki `role: "system"`.

Jika klien mengirim pesan percakapan tanpa system prompt (misalnya hanya `[{"role": "user", "content": "hello"}]`), upstream mengembalikan:
```json
{"code": 11128, "msg": "first message is not system prompt"}
```
Jika array `messages` diawali dengan elemen system prompt (misal: `[{"role": "system", "content": "you are helpfull assistant!"}, ...]`), request diproses dengan sukses (`200 OK`).

---

## 4. Solusi & Perbaikan yang Diterapkan

1. **Injeksi Header Channel Verification di `core/providers/codebuddy/headers.go`**:
   - Menambahkan generator UUID hex 32-karakter `GenerateHexUUID()`.
   - Mengisi header wajib:
     - `X-Conversation-Request-ID`
     - `X-Conversation-Message-ID`
     - `X-Request-ID`
     - `X-Requested-With: XMLHttpRequest`
   - Memungkinkan override melalui context `ExtraHeaders`, request `ExtraParams`, atau konfigurasi provider.

2. **Normalisasi Pesan Otomatis di `core/providers/codebuddy/codebuddy.go`**:
   - Mengimplementasikan `normalizeCodeBuddyRequest(request *schemas.BifrostChatRequest)`:
     - Memeriksa apakah `request.Input[0].Role == schemas.ChatMessageRoleSystem`.
     - Jika tidak ada system prompt, otomatis menambahkan system message default: `"you are helpfull assistant!"`.
     - Jika sudah ada system prompt, tidak mengubah apapun.
