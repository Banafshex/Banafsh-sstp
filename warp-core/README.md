# warp-core

هستهٔ Go پروژهٔ WARP. **محصول، اپ اندروید است**؛ این ماژول در نهایت به‌صورت
`AAR` (gomobile) داخل `app/` مصرف می‌شود و در همان پروسه اجرا می‌گردد. طراحی و
نقشهٔ راه: [`docs/warp/`](../docs/warp/README.md).

## وضعیت

| مرحله | محتوا | وضعیت |
|---|---|---|
| F2 | `config`، `identity`، `register`، `logx` + ابزار دِو | ✅ تمام (۴۳ تست + ۳۰ حالت جدولی، CI سبز) |
| F3 | `endpoints` + `route/wireguard` + `engine` | در انتظار |
| F4 | `AAR` + `WarpVpnService` + UI | در انتظار |
| بعد | MASQUE، WARP-in-WARP، fragment، quota، Worker | در انتظار |

## چه چیزی در F2 تست شده است

| بسته | تست‌ها |
|---|---|
| `internal/config` | پیش‌فرض‌ها، ۳۰ حالت نامعتبر، قاعدهٔ ۱۱ (کشور بدون trace)، زنجیرهٔ fallback و حذف مرحلهٔ Worker، BOM/trailing، **اعتبارسنجی نمونهٔ مستندشده** (`docs/warp/warp.config.example.json`) |
| `internal/identity` | بردار RFC 7748، clamp وایرگارد، ذخیره/بازخوانی با مجوز 0600، تشخیص عدم‌تطابق کلید، فایل tmp یتیم |
| `internal/register` | هدرها و بدنهٔ درخواست، سه fixture، پورت ۰→۲۴۰۸، `reserved` از `client_id`، پیمایش نسخهٔ API، ۴۲۹ بدون پیمایش، بدنهٔ >۱MB، پاسخ بدون peer، نرمال‌سازی endpoint، ذخیرهٔ device |
| `internal/logx` | redaction نام فیلد + اسکراب مقدار ثبت‌شده، فیلتر سطح، rotate (current + 2)، Tail، مجوز فایل، nil-safe |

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
```

`dev-data/identity.json` و `dev-data/device.json` با مجوز `0600` نوشته می‌شوند و
نباید در گیت قرار بگیرند.

## قواعد مهم کد

1. **هیچ وابستگی GPL.** فقط کتابخانه‌های MIT/Apache/BSD (طبق `docs/warp/02-libraries.md`).
2. **بدون `cgo` در این مرحله.** F2 عمداً فقط از کتابخانهٔ استاندارد استفاده می‌کند
   (`crypto/ecdh` به‌جای `x/crypto/curve25519`) تا بیلد و تست در هر محیطی ساده باشد.
3. **کانفیگ سخت‌گیر است**: فیلد ناشناخته خطاست؛ قاعدهٔ ۱۱ (کشور بدون
   `verify_egress` مجاز نیست) در `internal/config/config.go` اجرا می‌شود.
4. **لاگ محلی و بی‌مقصد**: `logx` فقط فایل JSONL می‌نویسد، با rotate و redaction
   دوبل (نام فیلد حساس + هر مقدار ثبت‌شده در `RegisterSecret`).
