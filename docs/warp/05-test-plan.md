<div dir="rtl">

# ۰۵ — برنامهٔ تست

اصل: هر ماژول مستقل تست می‌شود و **هیچ تستی به اینترنت واقعی وابسته نیست** مگر تست‌های `integration` که با تگ جدا و در CI اجرا می‌شوند. تست‌های زندهٔ WARP (که به شبکهٔ ایران/فیلترینگ حساس‌اند) دستی و مستند می‌مانند.

## ۱. هرم تست

```
        ┌──────────────────────────────┐
        │ دستی/میدانی: اپ روی گوشی،     │  ← چک‌لیست بند ۶
        │ شبکهٔ ایران، Wi-Fi/LTE        │
        ├──────────────────────────────┤
        │ integration: netns + nftables │  ← بند ۳ (تگ integration)
        ├──────────────────────────────┤
        │ قراردادی (contract): پاسخ‌های   │  ← بند ۲ (fixture، بدون شبکه)
        │ واقعیِ ذخیره‌شدهٔ API          │
        ├──────────────────────────────┤
        │ واحد: منطق خالص               │  ← بند ۱
        └──────────────────────────────┘
```

## ۲. تست واحد و قراردادی (بدون شبکه)

**وضعیت پوشش:** U1–U7 در F2 (۴۴ تست)؛ U8–U12 در F3a (۴۷ تست در `internal/endpoints`
و `internal/engine`، شامل I9 و I10 روی نسخهٔ جعلیِ API). U13–U22 با مرحله‌های بعدی می‌آیند.

| # | ماژول | تست | انتظار |
|---|---|---|---|
| U1 | `config` | هر ۱۱ قاعدهٔ اعتبارسنجی (`03-config.md` §۴) با یک فایل نامعتبر | پیام خطای دقیق + `error` |
| U2 | `config` | فیلد ناشناخته | خطا (strict) |
| U3 | `identity` | clamp کلید Curve25519 (`k[0]&=248`, `k[31]&=127`, `k[31]|=64`) | مطابق `wg genkey` |
| U4 | `register` | `parseDevice` روی ۳ fixture (v0a5641/v0a4471/v0a2158) | یکسان‌سازی: پورت `0`→`2408`، `reserved` از `client_id` |
| U5 | `register` | ۴۰۱/۴۲۹/۵۰۰/پاسخ `errors[]` | خطاهای تایپ‌شده، بدون panic |
| U6 | `register` | هیچ نسخهٔ API جواب نداد | `ErrAllVersionsFailed` با پیام واضح |
| U7 | `register` | enroll MASQUE: PEM → SPKI، pin کردن کلید | برابری با کلید fixture |
| U8 | `endpoints` | `parseTrace` روی نمونهٔ `cdn-cgi/trace` | `loc`, `colo`, `warp` درست |
| U9 | `endpoints` | مرتب‌سازی/score با ترکیب rtt و loss | ترتیب پایدار و یکتا |
| U10 | `endpoints` | فیلتر cooldown/blocked colo/کشور | حذف درست |
| U11 | `engine` | `backoff(n)` برای n=0..10 | صعودی، سقف `max_ms`، چوله در بازهٔ jitter |
| U12 | `engine` | `buildChain` با `worker.enabled=false` و `mode=worker` | خطای کانفیگ (نه panic) |
| U13 | `wgobfs` | `splitBind.Send` روی دیتاگرام ۱۴۸ بایتی | دو فراخوانی با مجموع طول برابر و بودجهٔ کاهش‌یافته |
| U14 | `wgobfs` | دیتاگرام غیر-handshake | بدون تغییر مسیر |
| U15 | `worker` | انکود VLESS/Trojan با مقصد domain/IP/IPv6 | بایت‌به‌بایت مطابق RFC/پیاده‌سازی مرجع |
| U16 | `worker` | `splitConn.Write` اولین نوشتن | دو `Write` روی اتصال زیرین، بقیه پاس‌بینی |
| U17 | `quota` | گذر از نیمه‌شب UTC | ریست شمارنده‌ها |
| U18 | `quota` | ۴۲۹ سه‌بار برای یک endpoint | `Rotate` + cooldown |
| U19 | `logx` | `redact=true` با پیام حاوی توکن/کلید/UUID | هیچ‌کدام در خروجی نیست |
| U20 | `logx` | چرخش در ۱MB | ۵ فایل، قدیمی‌ترین حذف |
| U21 | `masque` | ساخت TLS config: ALPN، SNI، CurvePreferences، pinning | مطابق مقادیر بند ۵ سند ۰۴ |
| U22 | `masque` | `initial_packet_size < mtu+45` (20 CID + 4 PN + 16 AEAD + ~5 capsule) | خطای اعتبارسنجی؛ تست رگرسیون باگ «تونل باز، داده‌ی بی‌پاسخ» |

## ۳. تست یکپارچه با شبکهٔ ساختگی (Linux, `-tags integration`)

ابزار: `ip netns` + `nftables` برای قطع/شکل‌دهی، `tc netem` برای افت و تأخیر، و **سرورهای جعلی**:
`httptest` برای API ثبت‌نام، یک سرور WireGuard محلی (wireguard-go به‌عنوان peer) به‌عنوان «WARP جعلی» با پاسخ trace ساختگی، و یک Worker جعلی (WebSocket + VLESS).

| # | سناریو | تنظیم | انتظار |
|---|---|---|---|
| I1 | UDP باز | بدون فیلتر | `wireguard` وصل می‌شود؛ `route.connected` + `loc` تأییدشده |
| I2 | UDP ۲۴۰۸ بسته | `nft add rule ip filter output udp dport 2408 drop` | `wireguard` در ۳ ثانیه رد می‌شود، `masque_h3` موفق |
| I3 | پورت‌های fallback | بستن ۲۴۰۸ و باز بودن ۵۰۰ | اتصال روی پورت ۵۰۰ (بدون تغییر مسیر) |
| I4 | UDP کاملاً بسته | `meta l4proto udp drop` | `masque_h3` سریع شکست می‌خورد، `masque_h2` (TCP 443) موفق — **معیار کلیدی الزام ۲** |
| I5 | UDP و TCP 443 بسته | + `tcp dport 443 drop` (به‌جز مسیر Worker) | `worker` موفق؛ اگر Worker هم نبود → `Failed` با پیام روشن |
| I6 | **DNS آلوده** | resolver تست: `engage.cloudflareclient.com` و `www.cloudflare.com` → `127.0.0.1` | اتصال باید کار کند: endpointها IP خام‌اند، trace با هدر `Host` و DNS داخل تونل (۱.۱.۱.۱) گرفته می‌شود |
| I7 | handshake خفه (بی‌پاسخ) | `drop` روی بسته‌های ورودی UDP | احترام دقیق به `stage_timeout` و `stage_attempts` (نه بیشتر) |
| I8 | افت ۳۰٪ | `tc qdisc add ... netem loss 30%` | بعد از پنجرهٔ `degraded` یک چرخش، بدون نوسان مکرر (flapping) |
| I9 | ۴۲۹ از API | سرور جعلی با `Retry-After` | backoff افزایشی، سقف، بدون حلقهٔ بی‌پایان |
| I10 | توکن منقضی | ۴۰۱ روی `PATCH`/`GET` | یک‌بار ثبت‌نام مجدد، نه بیشتر |
| I11 | fragment بی‌اثر | سرور جعلی که دیتاگرام split را رد می‌کند | بعد از `auto_disable_after` خودکار خاموش و اتصال بدون split |
| I12 | WARP-in-WARP | دو سرور جعلی تودرتو | اتصال برقرار؛ `ping` ۱۴۰۰ بایتی شکست، ۱۲۰۰ بایتی موفق (کنترل MTU) |
| I13 | سهمیهٔ Worker | شمارندهٔ درخواست تا سقف نرم | چرخش به نمونهٔ دوم؛ هر دو پر → بازگشت به مسیر WARP |
| I14 | IPv6 | endpoint v6 + `use_ipv6_endpoint` | مسیر سالم، بدون خطای `[ ]` در آدرس |
| I15 | routing ایران | `bypass_iran: true` | ترافیک به یک IP ایرانی بیرون از تونل می‌رود (`tcpdump` روی اینترفیس خروج) |
| I16 | restart/قطع شبکه | حذف پیش‌فرض route سپس بازگشت | تونل خودکار برمی‌گردد (حداکثر ۲ زنجیرهٔ کامل) |
| I17 | لاگ | اجرای کامل I1–I5 | فایل JSONL معتبر (هر خط JSON)، بدون توکن/کلید، اندازه و چرخش درست |

## ۴. تست‌های امنیت و حریم خصوصی

| # | تست | انتظار |
|---|---|---|
| P1 | هیچ درخواست خروجی به دامنه‌ای جز API کلادفلر، دایرکتوری، trace و Worker نرود (`tcpdump` + assertion) | فقط همان‌ها |
| P2 | `identity.json` و `quota.json` با مجوز `0600` | بررسی `ls -l` در تست |
| P3 | در لاگ `trace` هم هیچ کلید/توکن/UUID نباشد | grep منفی |
| P4 | فایل دایرکتوری دانلودشده اعتبارسنجی می‌شود (IP معتبر، پورت ۱..۶۵۵۳۵، کشور دوحرفی) | ورودی مخرب رد می‌شود |
| P5 | پاسخ API غول‌آسا (۱۰MB) | سقف بدنه (۱MB) و خطا |
| P6 | TLS pinning در MASQUE | کلید اشتباه → اتصال رد، بدون `InsecureSkipVerify` بی‌قید |

## ۵. CI

| ورک‌فلو | اجرا | کار |
|---|---|---|
| `warp-core-unit.yml` | هر push روی `warp-core/**` | `go vet`, `golangci-lint`, `go test ./...` (بدون تگ integration) — GOOS=linux/windows/darwin |
| `warp-core-integration.yml` | دستی + شبانه | `sudo` برای `ip netns`/`nftables`/`tc`؛ اجرای I1–I17 |
| `warp-core-release.yml` | تگ `warp-v*` | بیلد `linux/{amd64,arm64}`, `windows/amd64`, `darwin/arm64` با `-ldflags="-s -w"` |
| `warp-android-aar.yml` | دستی + روی تغییر `warp-core/**` | نصب NDK + `gomobile bind -target=android/arm64,android/arm`، انتشار آرتیفکت `warp-core.aar` |
| `build-apk.yml` (موجود) | — | فقط بعد از مرحلهٔ ۷ (ادغام) به AAR وابسته می‌شود |

> توجه: در این سندباکس نه Go نصب است نه Android SDK، و دسترسی به پروکسی ماژول‌های Go نیست؛ بنابراین تست‌ها **همین‌جا اجرا نمی‌شوند**. اگر بخواهید، مرحلهٔ ۲ شامل تست‌هایی است که در GitHub Actions سبز می‌شوند.

## ۶. چک‌لیست دستی (فیلد)

روی گوشی اندروید در شبکهٔ ایران (Wi-Fi و دادهٔ همراه):

1. اتصال با `mode: auto` و `country: auto` در شبکهٔ خانگی → مسیر نمایش‌داده‌شده + `loc` در لاگ منطقی است.
2. همان گوشی روی دادهٔ همراه (که UDP ۲۴۰۸ را می‌بندد) → سوئیچ خودکار به `masque_h2` در کمتر از ۱۰ ثانیه.
3. انتخاب `country: DE` → یا `DE · تأییدشده` نمایش داده شود، یا `DE · تأییدنشده` + پیام روشن؛ هرگز ادعای دروغ.
4. قطع/وصل Wi-Fi و LTE → تونل برمی‌گردد؛ دو تونل هم‌زمان نداریم.
5. «برنامه‌های بدون VPN» (بانک‌ها) در حالت WARP هم مستقیم بروند.
6. مصرف باتری در ۳۰ دقیقهٔ idle (keepalive ۲۵s) قابل‌قبول (هدف < ۳٪).
7. اسکرول ۲۰۰ خط لاگ در UI روان باشد (بدون خواندن فایل در هر فریم).
8. بستن اپ از «آخرین‌ها» در حین اتصال → سرویس foreground زنده بماند یا تمیز خاتمه یابد (نه تونل یتیم).

## ۷. معیار پذیرش هر مرحله

| مرحله | معیار |
|---|---|
| F2 (هویت/ثبت‌نام) | U3–U7، I9، I10 سبز؛ `banafsh-warp register` روی شبکهٔ واقعی یک `identity.json` معتبر می‌سازد |
| F3 (هستهٔ WireGuard) | I1، I3، I7، I15، I17 + اتصال واقعی به WARP و تأیید `warp=on` در trace |
| F4 (اندروید) | چک‌لیست بند ۶ (۱، ۳، ۴، ۵، ۶، ۷) + APK با AAR و بدون رگرسیون SSTP/L2TP |
| F5 (MASQUE) | I2، I4، U21، U22 + اتصال واقعی H3 و H2 |
| F6 (نست/fragment/quota) | I8، I11، I12، I13 |
| F7 (Worker) | I5، U15، U16 + اتصال واقعی به Worker خودتان |

</div>
