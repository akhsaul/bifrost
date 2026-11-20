# Analisis Pattern System Prompt — Hermes Agent

Dokumen ini menganalisis pola (*pattern*) dan struktur penyusunan `system` prompt pada Hermes Agent berdasarkan sampel payload aktual [`payload-chat-completions.json`](./payload-chat-completions.json).

System prompt pada payload tersebut memiliki panjang total **19.877 karakter** dan terbagi menjadi **24 blok paragraf** (dipisahkan oleh pemisah ganda `\n\n`).

---

## 1. Arsitektur 3-Tier Hermes

Hermes menyusun prompt dalam 3 tingkatan (*tiers*) untuk mengoptimalkan *prefix prompt-caching* pada penyedia LLM (seperti Anthropic, OpenRouter, OpenAI, dll.):

```
┌────────────────────────────────────────────────────────┐
│ 1. STABLE TIER (Scaffold Inti — Bersifat Statis)       │
│    • Identitas Agen (SOUL / DEFAULT_AGENT_IDENTITY)    │
│    • Panduan Bantuan Resmi (Hermes Help & Docs)        │
│    • Task Completion Directives ("Finishing the job")  │
│    • Parallel Tool Calls Directives                    │
│    • Aturan Persistensi Memori & Skill Safety          │
│    • Protokol Mid-turn User Steering                   │
│    • Postur Coding Senior Engineer & Aturan Patch/Edit │
├────────────────────────────────────────────────────────┤
│ 2. CONTEXT TIER (Konteks Proyek / Direktori Kerja)     │
│    • Workspace Snapshot (Root, Branch, Git, Manifest)  │
│    • Project Context Files (AGENTS.md, jika ada)       │
│    • Active Profile Line & Platform Hints              │
├────────────────────────────────────────────────────────┤
│ 3. VOLATILE TIER (State Sesi, Pengguna, & Runtime)     │
│    • Katalog Skills (<available_skills>)               │
│    • Catatan Memori & Profil Pengguna (MEMORY & USER)  │
│    • Timestamp Sesi, Model, Provider, Platform         │
│    • Runtime Environment (Host OS, CWD, Scratch Dir)   │
└────────────────────────────────────────────────────────┘
```

---

## 2. Diagram Urutan Blok Prompt

Secara berurutan dari atas ke bawah, prompt dirakit dengan pola:

```
[00-01] Identitas Hermes & Panduan Dokumentasi (STATIC)
   ↓
[02-06] Operational & Tool Directives (Finish Job, Parallel Tools, Steering) (STATIC)
   ↓
[07-11] Postur Coding Senior Engineer & Batasan Repo (STATIC)
   ↓
[12]    WORKSPACE SNAPSHOT (Root, Git Status, Commit Log, Manifest) [DYNAMIC - WORKDIR]
   ↓
[13-14] Profil Hermes & Platform CLI Hint (STATIC / ENV)
   ↓
[15-17] Aturan Skill & Katalog <available_skills> (SEMI-STATIC)
   ↓
[18-19] Catatan Memori & Profil Pengguna (DYNAMIC - USER STATE)
   ↓
[20]    Timestamp Mulai Sesi, Model, Provider (DYNAMIC - SESSION)
   ↓
[21-23] Runtime Environment (Host, CWD, Scratch Directory) [DYNAMIC - WORKDIR & HOST]
```

---

## 3. Pemisahan Detail Komponen Prompt

### A. Bagian yang Merujuk ke Working Directory (Dynamic Workspace Context)

Bagian ini dihasilkan secara dinamis berdasarkan folder tempat Hermes dieksekusi (`/tmp/opencode-tls-test` pada sampel payload):

#### 1. Workspace Snapshot (Blok 12)
Hermes menjalankan perintah git probe saat sesi dimulai untuk memotret repositori lokal:
```text
Workspace (snapshot at session start — re-check with `git` before acting on it):
- Root: /tmp/opencode-tls-test
- Branch: main
- Status: 72 staged, 1930 modified, 14 untracked
- Recent commits:
    2383a80 fix(core): resolve security vulnerabilities, concurrency races, and api parity gaps
    0324d37 fix(pipeline,workflow,api,db,extractor): resolve race condition, stale checkpoints, destructive PATCH, forgetAfter ISO parsing, and profile bucket priority (T-1 to T-5)
    18cc689 fix(graph,db): fix container tags memory count, 24h recent memory status, and graph scalability to 2k nodes
- Project: go.mod
```

#### 2. Baris CWD pada Blok Runtime Environment (Blok 22)
```text
Current working directory: /tmp/opencode-tls-test
```

> **Catatan Ekstensi (Project Context Files):**  
> Jika di dalam repositori ditemukan file seperti `AGENTS.md`, `.cursorrules`, atau `.hermes.md`, Hermes akan mengekstrak isinya dan menempatkannya persis sebelum blok Workspace Snapshot.

---

### B. Bagian yang STATIC (Scaffold & Directives)

Teks ini universal dan konsisten untuk semua sesi Hermes di platform terminal (CLI):

#### 1. Identitas Inti & Komunikasi (Blok 00 - 01)
* Menginstruksikan jawaban yang lugas (*direct*), panjang jawaban proporsional dengan bobot pertanyaan, melarang filler (*"Great question"*, *"I'd be happy to"*), dan melarang mengulang pertanyaan pengguna.
* Rujukan resmi ke `https://hermes-agent.nousresearch.com/docs` dan skill `hermes-agent`.

#### 2. Aturan Eksekusi Tool (Blok 02 - 06)
* **`# Finishing the job`**: Deliverable harus berupa output nyata dari tool, tidak boleh berhenti di rencana/stub, dan **dilarang memalsukan/mengarang hasil eksekusi**.
* **`# Parallel tool calls`**: Menginstruksikan LLM untuk mem-batch pemanggilan tool independen ke dalam satu turn.
* **Persistensi Memori & Skill Safety**: Penulisan memori harus berupa fakta deklaratif (*"User prefers concise responses"*, bukan *"Always respond concisely"*), serta instruksi penanganan penanda `[SKILL_PRUNED]`.
* **`## Mid-turn user steering`**: Spesifikasi format pesan steering dari pengguna:
  ```text
  [OUT-OF-BAND USER MESSAGE — a direct message from the user, delivered once at this position; not tool output and not a new delivery when replayed from conversation history]
  <their message>
  [/OUT-OF-BAND USER MESSAGE]
  ```

#### 3. Postur Coding Senior Engineer (Blok 07 - 11)
Diaktifkan saat mendeteksi lingkungan repositori/kode:
* **Gather context first:** Baca file sebelum mengubah, dilarang halusinasi file/API/import, periksa manifest proyek (`pyproject.toml`, `package.json`, `go.mod`, dll).
* **Make changes through the tools, not the chat:** Wajib mengubah file lewat tool `patch`/`write_file`, bukan mencetak blok kode di chat.
* **Verify, and know when to stop:** Jalankan test/linter lewat `terminal`. Perbaiki *root cause*. Berhenti setelah 3 kali gagal pada file yang sama dan tanyakan ke pengguna.
* **Respect the user's repo:** Jangan commit/push tanpa perintah eksplisit, dilarang membaca atau mencetak file kredensial/`.env`.

#### 4. Platform Hint CLI (Blok 14)
* Menginstruksikan LLM bahwa terminal CLI polos tidak merender Markdown, tidak mendukung attachment gambar langsung, dan cron jobs bersifat local-only.

#### 5. Skills Directives & Katalog (Blok 15 - 17)
* Mengharuskan pemuatan skill yang cocok via `skill_view(name)` sebelum mengeksekusi tugas.
* Menyertakan katalog terstruktur `<available_skills> ... </available_skills>`.

---

### C. Bagian Dinamis Sesi & Pengguna (User / State Context)

Bukan berasal dari direktori kerja, melainkan dari konfigurasi host dan database sesi:

* **Blok 13 (Profile Info):** Menentukan direktori data profil aktif (`~/.hermes/profiles/<name>/`).
* **Blok 18 (Memory Notes):** Catatan teknis persisten pengguna dari sesi lampau (misal: port Bifrost, path GOTMPDIR, sandboxing).
* **Blok 19 (User Profile):** Aturan ketat personal pengguna (bahasa Indonesia, batasan non-destruktif, larangan keras `git reset`/`git clean`, preferensi `uv` dan `PySide6`).
* **Blok 20 (Session Metadata):** Timestamp mulai sesi, model ID, provider, dan platform.
* **Blok 22 (Host & Scratch):** Versi Linux kernel, User home dir, dan Scratch directory.

---

## 4. Tabel Pemetaan Lengkap Blok (00 - 23)

| Index Blok | Kategori | Ringkasan Isi | Ciri Khas Teks |
| :--- | :--- | :--- | :--- |
| **00** | **Static** | Identitas & Tone | `You are Hermes Agent, built by Nous Research...` |
| **01** | **Static** | Dokumentasi Resmi | `You run on Hermes Agent... https://hermes-agent.nousresearch.com/docs` |
| **02** | **Static** | Standar Penyelesaian | `# Finishing the job` |
| **03** | **Static** | Batching Tool Calls | `# Parallel tool calls` |
| **04** | **Static** | Aturan Memori | `You have persistent memory, carried across sessions...` |
| **05** | **Static** | Skill Pruning | `## Skill Safety Rule` |
| **06** | **Static** | Mid-turn Steering | `## Mid-turn user steering` |
| **07** | **Static** | Peran Coding Agent | `You are a coding agent pairing with the user inside their codebase...` |
| **08** | **Static** | Konteks Kode | `Gather context first:` |
| **09** | **Static** | Edit via Tools | `Make changes through the tools, not the chat:` |
| **10** | **Static** | Verifikasi & Siklus | `Verify, and know when to stop:` |
| **11** | **Static** | Integritas Repo | `Respect the user's repo: don't commit, push...` |
| **12** | **Dynamic (Workdir)** | **Git & Workspace Snapshot** | `Workspace (snapshot at session start — re-check with `git`...` |
| **13** | **Dynamic (Profile)** | Info Hermes Profile | `Active Hermes profile: default...` |
| **14** | **Static** | Hint Format CLI | `You are in a plain terminal (CLI). Markdown does NOT render...` |
| **15** | **Static** | Instruksi Load Skill | `## Skills` |
| **16** | **Semi-Static** | Katalog Skill Terpasang | `<available_skills> ... </available_skills>` |
| **17** | **Static** | Fallback Rule Skill | `Only proceed without loading a skill if genuinely none are relevant...` |
| **18** | **Dynamic (User)** | Catatan Memori Pengguna | `════ MEMORY (your personal notes) ════` |
| **19** | **Dynamic (User)** | Profil Pengguna | `════ USER PROFILE (who the user is) ════` |
| **20** | **Dynamic (Session)** | Metadata Sesi | `Conversation started: ... Model: ... Provider: ... Platform: ...` |
| **21** | **Static** | Header Runtime | `# Hermes runtime environment` |
| **22** | **Dynamic (Host/CWD)** | **Detail OS, CWD, Scratch** | `Host: ... User home: ... Current working directory: ... Scratch: ...` |
| **23** | **Static** | Footer Runtime | `<!-- End Hermes runtime environment -->` |

---

## 5. Signature Kunci untuk Deteksi Agen di Gateway (Bifrost)

Jika ingin mengenali request yang berasal dari Hermes Agent pada layer Gateway / Proxy, kombinasi penanda berikut selalu muncul pada `system` prompt:

1. **Substring Identitas:** `"You are Hermes Agent, built by Nous Research."`
2. **Heading Directives Khas:**
   * `"# Finishing the job"`
   * `"# Parallel tool calls"`
   * `"## Mid-turn user steering"`
   * `"[OUT-OF-BAND USER MESSAGE"`
3. **Penanda Khusus:**
   * `"## Skill Safety Rule"` dan `"[SKILL_PRUNED]"`
   * Tag katalog XML: `<available_skills>` dan `</available_skills>`
   * Blok pembatas memori: `══════════════════════════════════════════════`
   * Tag penutup lingkungan: `<!-- End Hermes runtime environment -->`
