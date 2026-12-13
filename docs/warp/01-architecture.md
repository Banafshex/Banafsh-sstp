<div dir="rtl">

# ۰۱ — معماری

## ۱. تصویر کلی

سه لایه داریم: **رابط کاربری (Kotlin، اندروید)**، **هستهٔ Go** و **مسیرهای خروج** (WireGuard / MASQUE / Worker). هستهٔ Go فقط به‌صورت in-process از طریق `gomobile`/`AAR` داخل اپ اندروید اجرا می‌شود؛ محصول تک‌پلتفرمی است.

```mermaid
flowchart TB
    subgraph UI["لایهٔ رابط — Kotlin (Android)"]
        direction TB
        A1["Country picker<br/>mode / fragment"]
        A2["Route badge + local log<br/>WG | MASQUE | WARP-in-WARP | Worker"]
        A3["VpnService<br/>fd + protect()"]
    end

    subgraph CORE["warp-core (Go) — یک پیاده‌سازی"]
        direction TB
        C1["engine<br/>state machine + backoff"]
        C2["identity + register<br/>WG key / P-256 key"]
        C3["endpoints<br/>directory + health + trace"]
        C4["quota"]
        C5["logx<br/>JSONL + rotate + redact"]
        C6["config<br/>load / validate"]
    end

    subgraph ROUTES["مسیرهای خروج (روت‌ها)"]
        direction TB
        R1["route/wireguard<br/>wireguard-go + gVisor netstack"]
        R2["route/masque<br/>quic-go CONNECT-IP (H3 / H2)"]
        R3["route/warpinwarp<br/>WG device داخل netstack روت بیرونی"]
        R4["route/worker<br/>VLESS / Trojan over WS + uTLS"]
        R5["wgobfs<br/>split | awg junk"]
    end

    subgraph NET["شبکه"]
        N1["WARP ingress<br/>162.159.193.0/24:2408 (WG)"]
        N2["WARP ingress<br/>162.159.198.0/24:443 (MASQUE)"]
        N3["CF Worker<br/>wss://.../ws"]
        N4["Cloudflare API<br/>api.cloudflareclient.com/v0aXXXX/reg"]
    end

    A1 --> C6
    A2 --> C1
    A3 --> C1
    C6 --> C1
    C1 --> C2 --> N4
    C1 --> C3
    C3 --> C2
    C1 --> R3
    C1 --> R1
    C1 --> R2
    C1 --> R4
    R1 --> R5
    R3 --> R1
    R5 --> N1
    R2 --> N2
    R4 --> N3
    C1 --> C4
    C1 --> C5
    C4 --> C3
```

## ۲. ماژول‌ها و مرزهای مسئولیت

| ماژول (پکیج Go) | مسئولیت | ورودی | خروجی | چیزی که **نباید** انجام دهد |
|---|---|---|---|---|
| `internal/config` | خواندن YAML/JSON، schema، پیش‌فرض‌ها، اعتبارسنجی | فایل/رشته | `Config` | I/O شبکه |
| `internal/identity` | تولید/نگهداری کلید WG و P-256؛ ذخیرهٔ امن `identity.json` (0600) | مسیر داده | `Identity` | تماس با API |
| `internal/register` | POST `/reg`، PATCH enroll، خطاها، نسخهٔ API، backoff روی 429/5xx | `Identity`, `Config` | `Device{id, token, peer, addrs}` | انتخاب endpoint |
| `internal/endpoints` | دایرکتوری کشور→IP، health-check، trace، امتیازدهی، کش، به‌روزرسانی از URL | `Config`, `Device` | لیست مرتب `Candidate` | تونل دائمی |
| `internal/engine` | state machine، بودجهٔ هر مرحله، backoff، رویدادها، وضعیت | کانفیگ + منابع | `Status`/رویداد | پروتکل خام |
| `internal/route/wireguard` | ساخت device، bind، MTU، reserved، تشخیص handshake | `Candidate`, `Identity` | `Session` (net.Conn/stack) | سیاست fallback |
| `internal/route/masque` | TLS pinning، QUIC/H2، CONNECT-IP، capsule framing | `Device` (MASQUE) | `IpConn` | سیاست fallback |
| `internal/route/warpinwarp` | روت بیرونی + bind داخلی روی netstack بیرونی | دو `Candidate` | `Session` | — |
| `internal/route/worker` | VLESS/Trojan + WS + uTLS + fragment | `WorkerConfig` | `net.Conn` داخل تونل | — |
| `internal/route/wgobfs` | شکستن دیتاگرام handshake، padding، junk | bind | bind | رمزنگاری |
| `internal/datapath` | TUN fd اندروید، netstack، `protect()` | fd | `io` مسیر بسته | پروتکل |
| `internal/quota` | شمارنده روزانه per-endpoint/worker، سیگنال‌ها، چرخش | رویدادها | تصمیم چرخش | شبکه |
| `internal/logx` | لاگ JSONL محلی، rotate، redaction | رویدادها | فایل + استریم UI | ارسال به سرور |
| `mobile/` | سطح gomobile: `Start(fd, mtu, cfg)`, `Stop`, `Status`, `Protector` | — | — | — |

## ۳. مسیر بسته (packet flow)

**الف) WireGuard، اندروید (مسیر سریع، پیش‌فرض):**

```
برنامه‌ها → VpnService TUN (fd) → wireguard-go(tun=fd) → UDP 2408 → WARP
```
هیچ netstackی در مسیر نیست؛ `wireguard-go` مستقیم روی fd کار می‌کند. سوکت‌های خروجی هسته باید با `VpnService.protect(fd)` محافظت شوند تا حلقهٔ مسیریابی نسازیم (بند ۶).

**ب) MASQUE، اندروید:**

```
برنامه‌ها → TUN → gVisor netstack → CONNECT-IP stream (QUIC یا H2/TCP443) → WARP
                                  ↘ DNS داخل تونل: 1.1.1.1
```

**ج) WARP-in-WARP:**

```
برنامه‌ها → TUN → netstack داخلی → device داخلی (WG) → bind روی netstack بیرونی → device بیرونی (WG) → UDP 2408 → WARP#1 → WARP#2
```
دو stack مستقل گوگل، پس تخصیص تکراری `172.16.0.2` تداخلی ندارد. MTU داخلی باید از MTU بیرونی کوچک‌تر باشد (`1240` یا کمتر).

**د) Worker (VLESS/Trojan روی WS):**

```
برنامه‌ها → TUN/netstack → dialer کلاینت مینیمال → uTLS (ClientHello تکه‌تکه) → WSS → Worker → اینترنت
```

## ۴. ماشین حالت اتصال

```mermaid
stateDiagram-v2
    [*] --> Idle
    Idle --> EnsureIdentity: Connect
    EnsureIdentity --> SelectEndpoint: have device
    EnsureIdentity --> Register: no device / expired
    Register --> SelectEndpoint: ok
    Register --> Backoff: 429 / 5xx
    SelectEndpoint --> Attempt: candidate list for country
    Attempt --> Connected: handshake ok + trace ok
    Attempt --> NextRoute: timeout / handshake fail / trace mismatch
    NextRoute --> Attempt: next stage in fallback_chain
    NextRoute --> Backoff: chain exhausted
    Connected --> Degraded: loss high / quota signal
    Degraded --> Attempt: rotate endpoint / re-register
    Backoff --> Attempt: delay = min(base*2^n, max) * jitter
    Connected --> Idle: Disconnect
```

قواعد کلیدی:

- هر مرحله **بودجه** دارد (`stage_timeout`، `stage_attempts`)، پس زنجیره هرگز بی‌نهایت طول نمی‌کشد.
- `Connected` فقط وقتی اعلام می‌شود که **هر دو** شرط برقرار باشد: handshake کامل + تأیید خروج (اگر `verify_egress: true`)؛ در غیر این صورت وضعیت `Connected (unverified)` است.
- `Degraded` آستانه‌دار است (loss > 20% طی ۳۰ ثانیه، یا نرخ دانلود < آستانه برای ۶۰ ثانیه) تا لرزش شبکه باعث چرخش بی‌مورد نشود.
- ترتیب پیش‌فرض زنجیره (قابل تغییر در کانفیگ): `warp_in_warp → wireguard → masque_h3 → masque_h2 → worker`.

## ۵. محدودیت‌های واقعی هر مسیر (که طراحی را شکل داده‌اند)

| مسیر | انتخاب کشور | UDP لازم؟ | نکتهٔ عملی |
|---|---|---|---|
| WireGuard | **بله** (IP/پورت endpoint) | بله (2408/500/1701/4500) | در شبکه‌ای که UDP مسدود/شکل‌دهی‌شده، handshake اصلاً برنمی‌گردد → باید سریع (۳ ثانیه) رد شود |
| MASQUE H3 | **نه** — edge تخصیصی در پاسخ enroll | بله (UDP 443/2408/…) | سریع‌ترین و کم‌سربارترین مسیر MASQUE |
| MASQUE H2 | **نه** | نه (TCP 443) | تنها مسیری که با «UDP کاملاً بسته» کار می‌کند |
| WARP-in-WARP | بله (endpoint بیرونی) | بله | برای عبور از فیلترِ خودِ WARP یا تغییر colo کاربرد دارد؛ هزینه: RTT دوبرابر |
| Worker | نه (خروج Worker) | نه | نیازمند Worker کاربر؛ سقف روزانهٔ رایگان دارد |

جزئیات مهم MASQUE:

1. ثبت‌نام MASQUE **دو مرحله** است: ابتدا دستگاه WireGuard با کلید Curve25519 ساخته می‌شود، سپس با `PATCH /reg/{id}` به `key_type: secp256r1` و `tunnel_type: masque` تبدیل می‌شود. آدرس‌های تونل و کلید عمومی edge فقط در پاسخ مرحلهٔ دوم می‌آیند.
2. کلاینت باید **گواهی کلاینت self-signed P-256** بسازد و کلید عمومی edge را **pin** کند (زنجیرهٔ گواهی edge صادرشده توسط روت اختصاصی Cloudflare است و در ریشه‌های عمومی نیست).
3. Cloudflare در CONNECT-IP از RFC 9484 کامل پیروی نمی‌کند: بدنهٔ capsule نوع `0x00` باید **بستهٔ IP خالص بدون Context ID** باشد و هدر `capsule-protocol: ?1` لازم است. این انحراف در `connect-ip-go` (فورک usque) پوشش داده شده است.
4. رکورد دستگاه به edge ثبت‌شده گره می‌خورد؛ CONNECT-IP از یک node دیگر با `CRYPTO_ERROR 0x131 access denied` رد می‌شود. پس حالت «انتخاب کشور» برای MASQUE = **ثبت‌نام دوباره** (تا edge دیگری بگیریم)، نه تغییر IP.

## ۶. رابط Kotlin ↔ Go (اندروید)

gomobile فقط انواع ساده و interface را پشتیبانی می‌کند؛ پس سطح تماس کوچک و رشته‌محور است:

```go
// package mobile (gomobile bind)
type Protector interface {
    Protect(fd int32) bool   // → VpnService.protect(fd)
}

type Listener interface {
    OnEvent(json string)     // وضعیت/لاگ/تغییر مسیر
}

type Controller struct{ /* ... */ }

func NewController(dataDir string, protector Protector, listener Listener) *Controller
func (c *Controller) Start(tunFD int32, mtu int32, configJSON string) string // "" = ok، وگرنه پیام خطا
func (c *Controller) Stop()
func (c *Controller) Status() string        // JSON
func (c *Controller) SetCountry(code string) // "DE" | "NL" | ... | "auto"
func (c *Controller) Scan(limit int) string // JSON: نتایج اسکن
```

نقشهٔ fd → protect: در `conn.Bind` تابع `Control` را طوری می‌گذاریم که fd سوکت را بگیرد و به `Protector.Protect` بدهد. بدون این کار، بسته‌های UDP خودِ تونل داخل تونل می‌افتند و اتصال هرگز برقرار نمی‌شود — این رایج‌ترین باگ پیاده‌سازی‌های اندرویدی است.

سمت Kotlin:

- `service/WarpVpnService.kt` — `VpnService`؛ `Builder` با `addAddress("172.16.0.2/32")`, `addDnsServer("1.1.1.1")`, `setMtu(1280)`؛ مسیرهای ایران با همان منطق `IranRanges` مستثنی می‌شوند؛ `establish()` → fd → `Controller.Start`.
- `WarpBridge.kt` — مثل `L2tpBridge` فعلی: پرچم‌های `banafsh_ui` (`warp_active`)، متن وضعیت، لاگ، تلاش مجدد بعد از قطع شبکه.
- `Protocol.kt` — افزودن `WARP("warp", Engine.WARP, "warp", …)`؛ `ProtocolSwitch` یک شاخهٔ جدید می‌گیرد (کامپایلر به‌خاطر `when` غیرجامع راهنمایی می‌کند).
- UI — انتخاب کشور در همان صفحهٔ خانه (چیپ کشور + مسیر فعال روی دکمهٔ اتصال)، و صفحهٔ «لاگ محلی».

## ۷. ابزار توسعه (فقط برای CI/دِو)

محصول فقط اندروید است، اما برای تست منطق بدون گوشی، یک `cmd/devtool` کوچک در همان ماژول هست که **منتشر نمی‌شود**:

```
go run ./cmd/devtool config check -f warp.json     # اعتبارسنجی کانفیگ
go run ./cmd/devtool register -data ./dev-data     # ثبت‌نام واقعی + نوشتن identity.json
go run ./cmd/devtool status -data ./dev-data       # وضعیت دستگاه/توکن
```

- این ابزار روی هاست (لینوکسِ CI) اجرا می‌شود، نه روی گوشی، و هیچ TUN یا پروکسی‌ای نمی‌سازد.
- هر چیزی که به TUN/protect مربوط است فقط در AAR و `WarpVpnService` تست می‌شود.
- اگر بعداً دسکتاپ لازم شد، همین هسته بدون تغییر منطق قابل بسته‌بندی است؛ اما الان در دامنه نیست (و `wintun.dll` با لایسنس GPL-2.0 هم از مخزن حذف شد).

## ۸. تصمیم‌های آگاهانه‌ای که ممکن است سؤال‌برانگیز باشند

1. **هستهٔ Go جدا از اپ Kotlin.** چون MASQUE در اکوسیستم Kotlin/Android عملاً کتابخانهٔ بالغ ندارد (Cronet قابلیت CONNECT-IP ندارد). یک هسته، دو پلتفرم، یک مجموعه تست.
2. **`wireguard-go` به‌جای `boringtun`.** boringtun کتابخانهٔ رمزنگاری است نه کلاینت کامل (TUN/netstack ندارد) و برای «کلاینت کامل» باید همهٔ لایهٔ داده را خودمان بنویسیم. (`boringtun` در `02-libraries.md` به‌عنوان گزینهٔ جایگزین بررسی شده است.)
3. **هیچ ارسال telemetry.** لاگ فقط محلی است؛ فیلدهای حساس (کلید، توکن، UUID) همیشه redact می‌شوند.
4. **`country` یک «ترجیح» است، نه تضمین** — و در UI هم همین‌طور نمایش داده می‌شود (مثلاً «DE · تأییدشده» در برابر «نامشخص»).
5. **بدون WARP-in-WARP به‌عنوان پیش‌فرض در اولین نسخه:** F4 فقط WireGuard + انتخاب کشور + لاگ است تا کاربر سریع به یک APK کارا برسد.

</div>
