# warp-core

هستهٔ Go پروژهٔ WARP. **محصول، اپ اندروید است**؛ این ماژول در نهایت به‌صورت
`AAR` (gomobile) داخل `app/` مصرف می‌شود و در همان پروسه اجرا می‌گردد. طراحی و
نقشهٔ راه: [`docs/warp/`](../docs/warp/README.md).

## وضعیت

| مرحله | محتوا | وضعیت |
|---|---|---|
| F2 | `config`، `identity`، `register`، `logx` + ابزار دِو | ✅ تمام (۴۴ تست + ۳۰ حالت جدولی) |
| F3a | `endpoints` (دایرکتوری/کش/score/انتخاب/تأیید) + `engine` (زنجیره/backoff/۴۰۱/۴۲۹) | ✅ تمام (۴۷ تست) |
| F3b-1 | `route/wireguard`: handshake واقعی بدون TUN (`probeTUN` + `watchBind`) + `devtool probe` | ✅ تمام (۷ تست) |
| F3b-2 | مسیر دادهٔ واقعی (`tun/netstack`) + trace داخل تونل (`endpoints.Tracer`) + `engine.Runner` واقعی | ✅ تمام (۱۰۴ تست) |
| F4 | `AAR` + `WarpVpnService` + UI | در انتظار |
| بعد | MASQUE، WARP-in-WARP، fragment، quota، Worker | در انتظار |

**۱۰۴ تست** در کل (۴۴ + ۴۸ + ۱۲)؛ همه بدون شبکه: هر جایی که «سوکت» لازم است پشت یک
اینترفیس (`Handshaker`، `Tracer`، `Runner`، `Registrar`) پنهان شده و تست نسخهٔ
جعلی آن را می‌دهد. تست‌های واقعی شبکه فقط در `-tags integration` (سند ۰۵ §۳).

## چه چیزی تست شده است

| بسته | تست‌ها |
|---|---|
| `internal/config` | پیش‌فرض‌ها، ۳۰ حالت نامعتبر، قاعدهٔ ۱۱ (کشور بدون trace)، زنجیرهٔ fallback و حذف مرحلهٔ Worker، BOM/trailing، **اعتبارسنجی نمونهٔ مستندشده** (`docs/warp/warp.config.example.json`) |
| `internal/identity` | بردار RFC 7748، clamp وایرگارد، ذخیره/بازخوانی با مجوز 0600، تشخیص عدم‌تطابق کلید، فایل tmp یتیم |
| `internal/register` | هدرها و بدنهٔ درخواست، سه fixture، پورت ۰→۲۴۰۸، `reserved` از `client_id`، پیمایش نسخهٔ API، ۴۲۹ بدون پیمایش، بدنهٔ >۱MB، پاسخ بدون peer، نرمال‌سازی endpoint، ذخیرهٔ device |
| `internal/logx` | redaction نام فیلد + اسکراب مقدار ثبت‌شده، فیلتر سطح، rotate (current + 2)، Tail، مجوز فایل، nil-safe |
| `internal/endpoints` | پارس نمونهٔ مستندشدهٔ دایرکتوری، نسخهٔ جدیدتر، رد ورودی بد بدون از کار انداختن کل فایل، `country_index`، آمار کشور، `cdn-cgi/trace` (بدنهٔ واقعی + HTML کپتیو‌پورتال)، سه‌حالتهٔ `Judge` (`warp=off`، `loc=XX`، عدم‌تطابق)، `Verify`، score/رتبهٔ پایدار، فیلتر کشور/colo مسدود/cooldown، پورت‌های fallback، `MASQUE` که پورتش را نگه می‌دارد، seed pool از CIDR، prober با سقف هم‌زمانی و timeout، کش (round-trip، TTL، فایل خراب، merge که تأیید را از دست نمی‌دهد) |
| `internal/route/wireguard` | تبدیل base64↔hex کلیدها (خطای طول، نه handshake بی‌صدا)، متن IPC و اجبار `listen_port`/endpoint، بستهٔ IPv4 ساخته‌شده، `probeTUN` (یک بسته، بعد انتظار تا Close)، `watchBind` (نوع ۴ نادیده، نوع ۲ سیگنال، RTT از ساعت تزریقی)، **handshake واقعی بین دو دستگاه wireguard-go روی loopback** + timeout روی endpoint خاموش، و برای F3b-2: **مسیر دادهٔ کامل روی loopback** (دو netstack، درخواست HTTP داخل تونل، trace پارس‌شده)، تحویل تونل از `Runner` (و استفادهٔ بعدی از آن)، شکست سریع روی endpoint خاموش، و پارس/رد پاسخ با dialer جعلی (کپتیو‌پورتال، ۵۰۳، URL غیر HTTP) |
| `internal/engine` | سری backoff (صعودی، سقف، چوله)، زنجیره (حذف Worker بی‌پیکربندی، خطای `mode=worker`، مرحلهٔ ناشناس، تکراری)، failover سریع داخل راند، دقیقاً `stage_attempts × stage_timeout`، توقف روی `max_consecutive_failures`، لغو context، **I9** (۴۲۹ با `Retry-After` سقف‌دار، بدون حلقه)، **I10** (۴۰۱ → دقیقاً یک ثبت‌نام مجدد) |

## اجرای تست‌ها

```bash
cd warp-core
go test ./...
go vet ./...
```

CI تست را با `-timeout 120s` اجرا می‌کند: یک hang باید گوروباتین‌دامپ بدهد، نه یک
جاب «در حال اجرا» برای ده دقیقه. همان ورک‌فلو، خروجی هر بستهٔ ناموفق را به‌صورت
annotation منتشر می‌کند (سرِ `panic:` و tail)، چون لاگ کامل جاب از سندباکس توسعه
قابل خواندن نیست.

تست‌های F2 به شبکه نیاز ندارند: سرور API با `httptest` شبیه‌سازی می‌شود و
fixtureها در `internal/register/testdata/` هستند (توکن‌های ساختگی).

## ابزار دِو (منتشر نمی‌شود)

```bash
go run ./cmd/devtool config init -o warp.json -country DE
go run ./cmd/devtool config check -f warp.json
go run ./cmd/devtool register -data ./dev-data            # ثبت‌نام واقعی WARP
go run ./cmd/devtool status   -data ./dev-data

# بدون هیچ سوکتی: بازرسی یک دایرکتوری و یک پاسخ trace ذخیره‌شده
go run ./cmd/devtool endpoints -f ../docs/warp/warp-endpoints.example.json -ports 2408,500
go run ./cmd/devtool trace     -f trace.txt -country DE

# تنها قدمی که واقعاً شبکه می‌خواهد: handshake به endpointها (L0)
go run ./cmd/devtool probe -data ./dev-data -limit 16 -concurrency 8

# همان اسکن + خواندن cdn-cgi/trace داخل تونل (L1): loc/colo/warp و حکم «تأییدشده»
go run ./cmd/devtool probe -data ./dev-data -limit 8 -trace -trace-limit 3 -country DE

# کل زنجیره در یک پروسه: رتبه‌بندی با handshake، اتصال واقعی، trace داخل تونل
go run ./cmd/devtool connect -data ./dev-data -limit 8 -country auto -hold 15s
```

`devtool endpoints` فایل نمونه را با برچسب «SAMPLE» نشان می‌دهد؛ کشورهای داخل آن
ساختگی‌اند و هیچ ادعایی دربارهٔ خروجی واقعی WARP نمی‌کنند.

`dev-data/identity.json` و `dev-data/device.json` با مجوز `0600` نوشته می‌شوند و
نباید در گیت قرار بگیرند.

## قواعد مهم کد

1. **هیچ وابستگی GPL.** فقط کتابخانه‌های MIT/Apache/BSD (طبق `docs/warp/02-libraries.md`).
2. **بدون `cgo`.** تا F3a فقط کتابخانهٔ استاندارد استفاده می‌شد (`crypto/ecdh` به‌جای
   `x/crypto/curve25519`)؛ از F3b-1 یک وابستگی بیرونی هست: `golang.zx2c4.com/wireguard`
   (MIT، تگ `0.0.20250522`) و از F3b-2 `gvisor.dev/gvisor` (Apache-2.0) که از
   `tun/netstack` وارد می‌شود. gVisor فقط در بیلدهایی هست که TUN کرنل ندارند
   (`tunnel_netstack.go` با تگ `!android`): AAR اندروید آن را حمل نمی‌کند و همان‌جا
   `VpnService` فایل‌دیسکریپتور TUN را می‌دهد. `go.sum` در CI با یک قدم `go mod tidy`
   ساخته می‌شود، چون سندباکس توسعه نه Go دارد نه `proxy.golang.org`؛ نسخه‌ها در
   `go.mod` قفل‌اند.
3. **کانفیگ سخت‌گیر است**: فیلد ناشناخته خطاست؛ قاعدهٔ ۱۱ (کشور بدون
   `verify_egress` مجاز نیست) در `internal/config/config.go` اجرا می‌شود.
4. **لاگ محلی و بی‌مقصد**: `logx` فقط فایل JSONL می‌نویسد، با rotate و redaction
   دوبل (نام فیلد حساس + هر مقدار ثبت‌شده در `RegisterSecret`).
