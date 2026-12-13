# warp-core

هستهٔ Go پروژهٔ WARP. **محصول، اپ اندروید است**؛ این ماژول در نهایت به‌صورت
`AAR` (gomobile) داخل `app/` مصرف می‌شود و در همان پروسه اجرا می‌گردد. طراحی و
نقشهٔ راه: [`docs/warp/`](../docs/warp/README.md).

## وضعیت

| مرحله | محتوا | وضعیت |
|---|---|---|
| F2 | `config`، `identity`، `register`، `logx` + ابزار دِو | ✅ تمام (۴۴ تست + ۳۰ حالت جدولی) |
| F3a | `endpoints` (دایرکتوری/کش/score/انتخاب/تأیید) + `engine` (زنجیره/backoff/۴۰۱/۴۲۹) | ✅ تمام (۴۷ تست) |
| F3b | `route/wireguard` + `datapath` (netstack) + probe و trace واقعی | در جریان |
| F4 | `AAR` + `WarpVpnService` + UI | در انتظار |
| بعد | MASQUE، WARP-in-WARP، fragment، quota، Worker | در انتظار |

**۹۱ تست** در کل (۴۴ + ۴۷)؛ همه بدون شبکه: هر جایی که «سوکت» لازم است پشت یک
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
| `internal/engine` | سری backoff (صعودی، سقف، چوله)، زنجیره (حذف Worker بی‌پیکربندی، خطای `mode=worker`، مرحلهٔ ناشناس، تکراری)، failover سریع داخل راند، دقیقاً `stage_attempts × stage_timeout`، توقف روی `max_consecutive_failures`، لغو context، **I9** (۴۲۹ با `Retry-After` سقف‌دار، بدون حلقه)، **I10** (۴۰۱ → دقیقاً یک ثبت‌نام مجدد) |

## اجرای تست‌ها

```bash
cd warp-core
go test ./...
go vet ./...
```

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
```

`devtool endpoints` فایل نمونه را با برچسب «SAMPLE» نشان می‌دهد؛ کشورهای داخل آن
ساختگی‌اند و هیچ ادعایی دربارهٔ خروجی واقعی WARP نمی‌کنند.

`dev-data/identity.json` و `dev-data/device.json` با مجوز `0600` نوشته می‌شوند و
نباید در گیت قرار بگیرند.

## قواعد مهم کد

1. **هیچ وابستگی GPL.** فقط کتابخانه‌های MIT/Apache/BSD (طبق `docs/warp/02-libraries.md`).
2. **بدون `cgo` در این مرحله.** تا پایان F3a فقط کتابخانهٔ استاندارد استفاده می‌شود
   (`crypto/ecdh` به‌جای `x/crypto/curve25519`) تا بیلد و تست در هر محیطی ساده باشد.
   اولین وابستگی بیرونی در F3b می‌آید: `golang.zx2c4.com/wireguard` (MIT).
3. **کانفیگ سخت‌گیر است**: فیلد ناشناخته خطاست؛ قاعدهٔ ۱۱ (کشور بدون
   `verify_egress` مجاز نیست) در `internal/config/config.go` اجرا می‌شود.
4. **لاگ محلی و بی‌مقصد**: `logx` فقط فایل JSONL می‌نویسد، با rotate و redaction
   دوبل (نام فیلد حساس + هر مقدار ثبت‌شده در `RegisterSecret`).
