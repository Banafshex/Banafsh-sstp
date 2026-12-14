<div dir="rtl">

# ۰۲ — انتخاب کتابخانه‌ها و وابستگی‌ها

## ۱. معیارها

1. فعال و نگه‌داری‌شده (کامیت در ۶ ماه گذشته).
2. لایسنس سازگار با MIT (اپ کنونی) — GPL ممنوع، MPL فقط اگر چاره‌ای نباشد.
3. قابل استفاده به‌صورت **کتابخانه** (نه فقط باینری)، چون باید درون یک پروسه با یک TUN کار کند.
4. قابل بیلد برای `linux/*`, `windows/amd64`, `android/arm64`, `android/arm`.

## ۲. تصمیم نهایی

| نقش | انتخاب | لایسنس | چرا این، نه گزینه‌های دیگر |
|---|---|---|---|
| WireGuard datapath | `golang.zx2c4.com/wireguard` (wireguard-go) | MIT | کلاینت کامل: `device`، `conn.Bind` قابل‌جای‌گزینی (برای fragment و protect)، `tun/netstack` روی gVisor. مرجع: `wireguard-android` |
| Userspace TCP/IP | `gvisor.dev/gvisor/pkg/tcpip/...` | Apache-2.0 | بالغ‌ترین netstack Go؛ همان چیزی که wireguard-go و ده‌ها کلاینت استفاده می‌کنند |
| MASQUE / CONNECT-IP | `github.com/Diniboy1123/connect-ip-go` (فورک) + `github.com/Diniboy1123/usque/api` به‌عنوان مرجع | MIT | تنها پیاده‌سازی متن‌بازِ **کارکردی** با Cloudflare (انحراف‌های RFC پوشش داده شده)، هم H3 هم H2 |
| QUIC / HTTP3 | `github.com/quic-go/quic-go` | MIT | استاندارد عملی Go؛ نیاز به تنظیمات خاص WARP (`ConnectionIDLength=20`, `InitialPacketSize=1350`) |
| TLS با اثرانگشت قابل‌کنترل | `github.com/refraction-networking/utls` | BSD-3-Clause | برای مسیر Worker: ClientHello تکه‌تکه/جعل fingerprint |
| Worker path — **انتخاب‌شده** (پلن A) | کلاینت مینیمال خودمان (VLESS + Trojan) روی `utls` + `gorilla/websocket` | MIT/BSD | کنترل کامل روی Fragment، حجم کم، لایسنس MIT (تصمیم تأییدشده) |
| Worker path — پلن ب | `github.com/xtls/xray-core` به‌عنوان کتابخانه (SOCKS محلی درون‌پروسه) | MPL-2.0 | فقط اگر کلاینت خودمان به بن‌بست بخورد؛ MPL همان فایل‌ها را copyleft می‌کند |
| YAML | `gopkg.in/yaml.v3` | MIT/Apache-2.0 | ساده و کافی |
| JSON (کانفیگ/وضعیت) | `encoding/json` استاندارد | — | بدون وابستگی |
| UUID/شناسهٔ نصب | `github.com/google/uuid` | BSD-3-Clause | `install_id` ۲۲ کاراکتری از همین تولید می‌شود |
| کلید Curve25519 | `golang.org/x/crypto/curve25519` | BSD-3-Clause | تولید جفت‌کلید WG + clamp استاندارد |
| HTTP/2 (MASQUE روی TCP) | `golang.org/x/net/http2` | BSD-3-Clause | لازم برای H2 CONNECT و دسترسی به `http2.Transport` |
| پل اندروید | `golang.org/x/mobile` (gomobile) | BSD-3-Clause | تولید AAR بدون نوشتن JNI دستی |
| تست شبکه | `netns`/`nftables` در CI لینوکس + `net/http/httptest` | — | شبیه‌سازی UDP بسته / DNS آلوده / خطای 429 |

## ۳. گزینه‌هایی که بررسی و رد شدند

| گزینه | لایسنس | دلیل رد |
|---|---|---|
| **sing-box** (`wireguard` endpoint، `vless`، `hysteria`، `fragment`) | **GPL-3.0** | لینک‌کردن آن، کل APK را GPL-3.0 می‌کند و با MIT بنفش ناسازگار است. اگر روزی بخواهیم کل پروژه GPL شود، این بهترین گزینه است (بسیار کامل‌تر) |
| **boringtun** | BSD-3-Clause | فقط موتور رمزنگاری است؛ TUN/netstack/Roaming ندارد. برای کلاینت کامل باید معادل wireguard-go را خودمان بنویسیم |
| **mihomo/Clash.Meta** (بستهٔ `transport/masque`، `type: masque`) | GPL-3.0 | همان مشکل لایسنس؛ ولی مرجع خوبی برای رفتار MASQUE است |
| **usque** به‌صورت باینری جداگانه | MIT | روی اندروید یعنی دو پروسه/دو TUN؛ منطقش را به‌صورت کتابخانه برمی‌داریم |
| **AmneziaWG** (`amneziawg-go`) | Apache-2.0 (تأیید در زمان افزودن) | به‌عنوان **استراتژی fragment/obfuscation** نگه داشته می‌شود، نه موتور اصلی (پارامترهای Jc/Jmin/Jmax/S1/S2/H1..H4 باید با سرور هماهنگ باشند؛ WARP این پارامترها را نمی‌پذیرد) → فقط اگر مسیر «junk packet قبل از handshake» جواب داد |
| **Cronet / OkHttp** برای MASQUE | — | Cronet قابلیت HTTP/3 CONNECT-IP ندارد؛ OkHttp هم فقط HTTP/1-2 بدون extended CONNECT |

## ۴. پیش‌نویس `go.mod` (مرحلهٔ ۲)

نسخه‌ها هنگام افزودن قفل می‌شوند؛ اینجا فقط نام ماژول‌ها مهم است:

```go
module github.com/Banafshex/Banafsh-sstp/warp-core

go 1.23

require (
    golang.zx2c4.com/wireguard v0.0.0-2023xxxx   // MIT
    gvisor.dev/gvisor v0.0.0-20250503011706-39ed1f5ac29c // Apache-2.0 (tun/netstack)
    github.com/quic-go/quic-go v0.5x.x           // MIT
    github.com/Diniboy1123/connect-ip-go v0.x    // MIT (فورک سازگار با Cloudflare)
    github.com/refraction-networking/utls v1.x   // BSD-3
    github.com/gorilla/websocket v1.5.x          // BSD-3 (مسیر WS)
    golang.org/x/crypto v0.x                     // BSD-3
    golang.org/x/net v0.x                        // BSD-3
    golang.org/x/mobile v0.x                     // BSD-3 (gomobile)
    github.com/google/uuid v1.x                  // BSD-3
)
```

**وضعیت واقعی (F3b-2):** دو ردیف در `go.mod` نشسته است:
`golang.zx2c4.com/wireguard v0.0.0-20250521234502-f333402bd9cb` (تگ `0.0.20250522`، MIT) و
`gvisor.dev/gvisor v0.0.0-20250503011706-39ed1f5ac29c` (Apache-2.0، همان نسخه‌ای که
wireguard-go خودش پین کرده). gVisor فقط از `tun/netstack` وارد می‌شود و آن هم پشت تگ
بیلد `!android` است: مسیر هاست/CI یک netstack واقعی می‌گیرد و AAR اندروید آن را حمل
نمی‌کند (آنجا TUN از `VpnService` می‌آید). بقیهٔ ردیف‌ها با مرحله‌های F5–F7 می‌آیند.

نکتهٔ `go.sum`: در سندباکس توسعهٔ فعلی نه Go هست نه `proxy.golang.org`، پس `go.sum`
ساخته نمی‌شود. نسخه‌ها در `go.mod` قفل‌اند و ورک‌فلوی `warp-core` قبل از بیلد یک قدم
`go mod tidy` دارد که فقط هش‌ها را پر می‌کند. این قدم را می‌توان با اولین
`go mod tidy` روی یک ماشین با Go حذف کرد (بعد از کامیت‌شدن `go.sum`).

نکته‌های بیلد:

- **gomobile به NDK و cgo نیاز دارد**؛ پس بیلد AAR در CI با `actions/setup-go` + NDK انجام می‌شود (نه روی سندباکس فعلی).
- برای اندروید فقط `arm64-v8a` و `armeabi-v7a` (و در صورت نیاز `x86_64` برای امولاتور) ساخته شود؛ هر ABI حدود ۸–۱۲ مگابایت.
- YAML در کد **وابستگی نیست**: قالب قانونی JSON است؛ نمونهٔ YAML فقط سند است (تبدیل YAML→JSON کار ابزارهای دِو است).

## ۵. لایسنس — سه نکتهٔ عملی

1. **اپ کنونی MIT است.** با انتخاب‌های بالا (MIT/Apache/BSD/MPL) این وضعیت حفظ می‌شود. اگر بعداً `sing-box` یا `mihomo` اضافه شود، کل توزیع باید GPL-3.0 شود — این یک تصمیم محصولی است، نه فنی.
2. **دامنهٔ محصول فقط اندروید است** (تأیید شما)؛ بنابراین `wintun.dll` (GPL-2.0) و کلاینت ویندوز از طرح حذف شدند و یکی از ریسک‌های لایسنس از بین رفت.
3. **کدهای usque (MIT) با ذکر منبع استفاده می‌شوند** (فایل `THIRD_PARTY_NOTICES.md` در مرحلهٔ ۲ ساخته می‌شود).

## ۶. ریسک وابستگی‌ها

| ریسک | اثر | کاهش |
|---|---|---|
| تغییر API ثبت‌نام کلادفلر (`v0a2158`→`v0a4471`→`v0a5641`) | ثبت‌نام بشکند | نسخه در کانفیگ + لیست fallback + تست قراردادی با نمونهٔ ذخیره‌شده |
| رفتار غیر-RFC کلادفلر در MASQUE | تونل باز شود ولی داده رد نشود | تکیه بر فورک connect-ip-go؛ تست دود با trace داخل تونل |
| `quic-go` با تنظیمات پیش‌فرض روی بعضی شبکه‌ها `PROTOCOL_VIOLATION` بدهد | قطع مکرر | `ConnectionIDLength=20`، `InitialPacketSize=1350`، یک تلاش مجدد خودکار (همان کاری که usque/می‌هومو می‌کنند) |
| `wireguard-go` با DPI شناسایی شود | handshake بی‌پاسخ | استراتژی `split` + `awg` + چرخش پورت/endpoint + مسیر MASQUE H2 |
| حجم AAR/APK | تجربهٔ نصب بد | `-ldflags="-s -w"`، ساخت فقط `arm64-v8a` (+`armeabi-v7a`)، جدا کردن مسیر Worker در بیلد جدا |
| نبود Go/NDK در این سندباکس | کد مرحلهٔ ۲ اینجا تست نمی‌شود | بیلد و تست در GitHub Actions (اینترنت آزاد دارد) + تست واحدهای بدون شبکه به‌صورت منطقی |

</div>
