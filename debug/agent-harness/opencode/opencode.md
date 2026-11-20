# all about agent `opencode-cli`
Sometime we need to detect which agent will goes to our gateway, so we need to document agent behavior. this guide doesn't explain specific AI model or how to bypass gateway limitation like opencode-free tier which has limitation.



## agent always sent this headers
 --header 'authorization: Bearer $API_KEY' \
 --header 'b3: 37ef5dfed0b3c66a97e87f747ffe888a-3b2e1d1111c3ec75-1-4fdd0ae564eaffec' \
 --header 'traceparent: 00-37ef5dfed0b3c66a97e87f747ffe888a-3b2e1d1111c3ec75-01' \
 --header 'user-agent: opencode/latest/2.2.5/cli' \
 --header 'x-opencode-client: cli' \
 --header 'x-opencode-org-id: org_01QSTVGVXA2FTQ8Z8Y9P0RK5PX' \
 --header 'x-opencode-project: 9027cc5a2c1321de60a2d71ccde6229d1152d6d3' \
 --header 'x-opencode-session: ses_e4f8f6aceffe2PZ5X4y9M7AqVd' \
 --header 'x-opencode-session-id: ses_e4f8f6aceffe2PZ5X4y9M7AqVd' \
 --header 'x-session-affinity: ses_e4f8f6aceffe2PZ5X4y9M7AqVd' \
 --header 'x-session-id: ses_e4f8f6aceffe2PZ5X4y9M7AqVd' 

 
### Cara generate `traceparent` (W3C Trace Context)
Format: `{version}-{trace-id}-{span-id}-{flags}`
* `version` = `00`
* `trace-id` = 16 byte acak = 32 hex, tidak boleh nol semua
* `span-id` = 8 byte acak = 16 hex, tidak boleh nol semua
* `flags` = `01` (sampled)
```python
import secrets
trace = secrets.token_hex(16)
span = secrets.token_hex(8)
tp = f"00-{trace}-{span}-01"
```


### Cara generate `b3` (Zipkin B3 single header)
Format: `{trace-id}-{span-id}-{sampled}-{parent-span-id}`. `traceparent` + `b3` sengaja dikirim dobel untuk kompatibilitas backend W3C vs Zipkin
* `trace-id`, `span-id` = sama dengan `traceparent` di atas
* `sampled` = `1`
* `parent-span-id` = 8 byte acak = 16 hex
```python
parent = secrets.token_hex(8)
b3 = f"{trace}-{span}-1-{parent}"
```


### Cara generate `x-opencode-org-id`
Format `org_01QSTVGVXA2FTQ8Z8Y9P0RK5PX` adalah pengenal ULID (Universally Unique Lexicographically Sortable Identifier) 128-bit yang diberi prefiks org_, dengan panjang total 30 karakter (4 karakter prefiks + 26 karakter ULID). opencode akan validasi nilai dari `x-opencode-org-id` dengan $API_KEY tetapi jika $API_KEY adalah "Bearer public" maka opencode tidak akan memverifikasi nilai `x-opencode-org-id`. **Dugaan terbaru**: sepertinya opencode melakukan limitasi reqs/day berdasarkan nilai dari `x-opencode-org-id`.

```python
import secrets
import time

CROCKFORD_BASE32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"


def encode_crockford_base32(value: int, length: int) -> str:
    chars = [""] * length
    for i in range(length - 1, -1, -1):
        chars[i] = CROCKFORD_BASE32[value & 0x1F]
        value >>= 5
    return "".join(chars)


def generate_org_id(timestamp_ms: int | None = None) -> str:
    if timestamp_ms is None:
        timestamp_ms = int(time.time() * 1000)

    # 48-bit timestamp (milidetik) -> 10 karakter Crockford Base32
    time_part = encode_crockford_base32(timestamp_ms & ((1 << 48) - 1), 10)

    # 80-bit acak kriptografis -> 16 karakter Crockford Base32
    rand_bits = secrets.randbits(80)
    rand_part = encode_crockford_base32(rand_bits, 16)

    return f"org_{time_part}{rand_part}"


if __name__ == "__main__":
    print(generate_org_id())
```



### Cara generate SHA1 project (`x-opencode-project`)
`x-opencode-project` adalah sha1 dari string format "git-remote:$repo" contohnya: "git-remote:github.com/akhsaul/bifrost", atau dari root git commit (git commit memiliki sha1 sehingga tidak perlu di wrap/convert ke sha1 lagi), atau sha1 dari string "global". Tetapi `x-opencode-project` ini hanya 1 arah dan tidak bisa di decode sehingga walau di isi nilai sha1 dari string "/tmp/bifrost-test" pun tidak masalah. Contoh isi dari `x-opencode-project` adalah 9027cc5a2c1321de60a2d71ccde6229d1152d6d3 .
```python
import hashlib, os, subprocess, urllib.parse

def from_remote(url: str) -> str:
    url = url.strip()
    if "://" in url:
        u = urllib.parse.urlparse(url)
        host, path = u.hostname or "", u.path
    else:
        left, path = url.split(":", 1)
        host = left.split("@")[-1]
    p = path.lstrip("/").removesuffix(".git").rstrip("/")
    norm = f"{host.lower()}/{p}"
    print(f"git-remote:{norm}")
    return hashlib.sha1(f"git-remote:{norm}".encode()).hexdigest()

# 1. Cek dari git remote origin
remote = subprocess.run(["git", "remote", "get-url", "origin"], capture_output=True, text=True).stdout.strip()
if remote:
    print("1. Dari git remote :", from_remote(remote), f"({remote})")

# 2. Cek dari file cache .git/opencode
common_dir = subprocess.run(["git", "rev-parse", "--git-common-dir"], capture_output=True, text=True).stdout.strip()
cache_path = os.path.join(common_dir, "opencode")
if os.path.exists(cache_path):
    print("2. Dari cache file :", open(cache_path).read().strip())

# 3. Cek dari root commit git
roots = subprocess.run(["git", "rev-list", "--max-parents=0", "--all"], capture_output=True, text=True).stdout.split()
if roots:
    print("3. Dari root commit:", sorted(roots)[0])

default = hashlib.sha1(f"global".encode()).hexdigest()
print("4. default:", default)
    

Output:
1. Dari git remote : 9dc20b006142d921ea0474629eab5930bc3cea00 ("git@github.com:akhsaul/bifrost.git" diubah menjadi "git-remote:github.com/akhsaul/bifrost")
2. Dari cache file : 9dc20b006142d921ea0474629eab5930bc3cea00
3. Dari root commit: 67080889b20d2884f538fcef2ad6a51776b210ee (commit awal di git log dan belum tentu git terbaru)
4. default: 9027cc5a2c1321de60a2d71ccde6229d1152d6d3
```


### Cara generate Session ID (`x-opencode-session`, `x-opencode-session-id`, `x-session-affinity` dan `x-session-id`)
`x-opencode-session`, `x-opencode-session-id`, `x-session-affinity` dan `x-session-id` berisi nilai yang sama: `<prefix>_ + 26 char`.

```ts
// packages/opencode/src/id/id.ts
const LENGTH = 26;
function randomBase62(length: number): string {
  const chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
  const bytes = randomBytes(length);
  let out = "";
  for (let i = 0; i < length; i++) out += chars[bytes[i] % 62];
  return out;
}
function create(prefix: string, direction: "descending"|"ascending", timestamp?: number): string {
  const now0 = BigInt(timestamp ?? Date.now()) * BigInt(0x1000) + BigInt(counter++);
  const now = direction === "descending" ? ~now0 : now0;
  const timeBytes = Buffer.alloc(6);
  for (let i = 0; i < 6; i++)
    timeBytes[i] = Number((now >> BigInt(40 - 8 * i)) & BigInt(0xff));
  return prefix + "_" + timeBytes.toString("hex") + randomBase62(LENGTH - 12);
}
// session = create("ses", "descending")
```

Struktur `ses_<12 hex><14 base62>`:

* 12 hex = `~(Date.now()*0x1000 + counter)` dipotong 48-bit. Bisa di-decode jadi timestamp ± counter, tapi ambigu modulo 2^36 ms (~2,17 tahun).
* 14 char = acak base62, tidak ada arti.

Python:

```python
import secrets, time
MASK = (1 << 48) - 1
CHARS = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
ts = int(time.time() * 1000)
now = (ts * 0x1000 + 1) & MASK
inv = (~now) & MASK
sid = f"ses_{inv:012x}" + "".join(secrets.choice(CHARS) for _ in range(14))
headers = {"x-opencode-session": sid, "x-opencode-session-id": sid, "x-session-affinity": sid, "x-session-id": sid}
```



## agent always sent this body
look at file payload-chat-completions.json

### agent using this system prompt (but looks like in the mid-paragraph is a workdir context)
we need to document a static piece and dynamic piece from system prompt.

