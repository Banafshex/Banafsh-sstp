<div dir="rtl">

# ۰۷ — ادغام در رابط اندروید: پروتکل سوم و انتخاب کشور

الزام شما: **WARP باید در همان بخشی بیاید که الان L2TP و SSTP انتخاب می‌شوند، و محل انتخاب سرور باید محل انتخاب کشور WARP شود.** این سند دقیقاً می‌گوید کدام تابع/فایل عوض می‌شود و کاربر چه می‌بیند. مبنا، کد فعلی اپ است (نه طرح فرضی).

## ۱. وضعیت فعلی (که دست نمی‌خورد)

| نقطه | کد فعلی | رفتار |
|---|---|---|
| لیست پروتکل‌ها | `Protocol.kt` → `enum class Protocol(id, engine, listKey, nameRes, descRes)` | دو عضو: `L2TP`, `SSTP` |
| انتخاب پروتکل | `MainActivity.showProtocolDialog()` | `Protocol.values().forEach` → هر عضو یک ردیف `item_protocol` با `nameRes`/`descRes`؛ انتخاب → `ProtocolSwitch.set()` |
| ذخیرهٔ انتخاب | `ProtocolSwitch` روی `banafsh_ui` کلید `protocol` | `server_list` هم ذخیره می‌شود تا سرورِ یک سرویس به سرویس دیگر پیشنهاد نشود |
| محل انتخاب سرور | `HomeFragment` کارت `cardServer` → `MainActivity.showFreeConfig()` → `ServerListActivity` | دو سطح: کشور → سرور؛ تست پینگ؛ نتیجه در `banafsh_ui` (`server_host`, `server_country`, `server_ping`, `server_list`) و `OscPrefKey.HOME_HOSTNAME` |
| نمایش در خانه | `HomeFragment.refresh()` | `tvFlag`, `tvAddress` (host[:port])، `tvPing`, `tvProtocol` |

نکتهٔ مهم: چون دیالوگ پروتکل روی `Protocol.values()` حلقه می‌زند، **افزودن یک عضو به enum، خودکار ردیف سوم را می‌سازد** — به شرطی که شاخه‌های `when (engine)` در `ProtocolSwitch` هم کامل شوند.

## ۲. سه تغییر، و نه بیشتر

1. **پروتکل سوم**
   ```kotlin
   internal enum class Engine { SSTP, L2TP, WARP }

   Protocol.WARP("warp", Engine.WARP, "warp", R.string.bs_protocol_warp, R.string.bs_protocol_warp_desc)
   ```
   `ProtocolSwitch` سه شاخه می‌گیرد: `running()` → `WarpBridge.isRunning()`، `stop()` → `WarpBridge.disconnect()`، `start()` → `ContextCompat.startForegroundService(WarpVpnService)`.

2. **همان دکمهٔ «سرور»، برای WARP می‌شود «کشور»**
   `MainActivity.showFreeConfig()` بر اساس `ProtocolSwitch.get()` تصمیم می‌گیرد: SSTP/L2TP همان `ServerListActivity`؛ WARP → `WarpCountryActivity` (اکتیویتی جدید، **با همان چیدمان‌ها**: `activity_server_list.xml`, `item_country.xml`, `item_free_server.xml`). دلیل جدا بودن: `ServerListActivity` به `FreeServer` و `ServerTester`/`IkeProbe` گره خورده و شاخه‌بندی داخل آن، دو مسیر سالم فعلی را به خطر می‌اندازد.

3. **کارت خانه برای WARP**
   - `tvAddress` → `🇩🇪 DE · تأییدشده` (یا `🇩🇪 DE · تأییدنشده` / `بدون کشور`)
   - `tvPing` → RTT آخرین handshake (اگر اندازه‌گیری شده)
   - `tvProtocol` → `WARP` (همان `protocol.id.uppercase()`)
   - زیر خط وضعیت، نشان مسیر: `WG` / `MASQUE` / `WARP-in-WARP` / `WORKER`

## ۳. صفحهٔ انتخاب کشور — دقیقاً چه چیزی نشان می‌دهد

```
┌──────────────────────────────────────────────┐
│  ←   کشور خروجی WARP                          │
├──────────────────────────────────────────────┤
│  ⚡ خودکار — نزدیک‌ترین سالم            ✓     │  ← همیشه ردیف اول
│  🇩🇪 آلمان      ۴ endpoint · FRA · ۴۲ms  ✓تأییدشده │
│  🇳🇱 هلند      ۲ endpoint · AMS · ۵۵ms  نامشخص     │
│  🇦🇪 امارات    ۱ endpoint · DXB          تأیید نشد │
│  🇹🇷 ترکیه     ۳ endpoint · IST · ۶۱ms  ✓تأییدشده │
├──────────────────────────────────────────────┤
│  [ تست دوباره ]        چهار کشور · ۱۰ endpoint  │
└──────────────────────────────────────────────┘
```

- **ردیف «خودکار»**: کشور ذخیره‌شده را پاک می‌کند (`warp_country=auto`).
- **زیرنویس هر کشور**: تعداد endpoint، colo (اگر از trace معلوم شده)، بهترین RTT، و **وضعیت تأیید**:
  | وضعیت | معنی |
  |---|---|
  | ✓ تأییدشده | اسکن شده و `loc` از `cdn-cgi/trace` با کد کشور یکی است |
  | نامشخص | هنوز اسکن نشده (فقط ادعای دایرکتوری) |
  | تأیید نشد | اسکن شد، ولی خروجی از کشور دیگری بود — با متن توضیح که WARP تضمین جغرافیایی نمی‌دهد |
- **دکمهٔ «تست دوباره»** = `WarpBridge.scan()`؛ وقتی تونل وصل است غیرفعال می‌شود (همان قاعدهٔ فعلی: «تست از داخل تونل گمراه‌کننده است»).
- **سطح دوم** (کلیک روی کشور): endpointهای همان کشور با `ip:port`، RTT، و وضعیت تأیید + گزینهٔ «انتخاب خودکار endpoint». انتخاب endpoint = پین کردن (`warp_endpoint`)، انتخاب کشور تنها = `warp_endpoint=""`.
- **حالت خالی**: اگر دایرکتوری دانلود نشد و اسکنی هم نیست → همان پیام‌های موجود `bs_load_failed` / `bs_load_stale`، ولی صفحه بسته نمی‌شود؛ ردیف خودکار + دکمهٔ تست می‌ماند.

## ۴. قرارداد Kotlin ↔ Go (AAR)

صفحه هیچ منطق پروتکلی ندارد؛ فقط مدل زیر را از `WarpBridge` می‌گیرد:

```kotlin
internal enum class Verified { VERIFIED, PENDING, FAILED }

internal data class WarpCountry(
    val code: String,        // "DE"
    val endpoints: Int,      // چند endpoint برای این کشور داریم
    val bestRttMs: Int,      // 0 = اندازه‌گیری نشده
    val colo: String?,       // "FRA"
    val state: Verified,
    val verifiedAt: Long?,   // epoch ms
    val name: String,        // نام محلی می‌شود، از Locale
)

internal data class WarpEndpoint(val address: String, val rttMs: Int, val state: Verified)
```

```kotlin
internal object WarpBridge {
    fun countries(): List<WarpCountry>      // از Controller.Countries() (JSON)
    fun endpoints(code: String): List<WarpEndpoint>
    fun scan(country: String = "", limit: Int = 64): ScanResult
    fun setCountry(code: String, endpoint: String = "")
    fun status(): WarpStatus                // route, country, loc, colo, bytes
    fun isRunning(): Boolean
}
```

منبع داده دو لبه دارد: **ادعا** از `warp_endpoints.json` (با ۴ میرور، همان‌هایی که اپ برای لیست سرورها استفاده می‌کند) و **اندازه‌گیری** از موتور Go (handshake + trace). صفحه فقط نتیجهٔ نهایی را می‌بیند؛ دانلود دایرکتوری و کش در Go است (`endpoints.directory_urls`, `endpoints.cache_ttl_minutes`).

## ۵. کلیدهای جدید در `banafsh_ui`

| کلید | مقدار | کاربرد |
|---|---|---|
| `warp_country` | `auto` یا `DE` | انتخاب کاربر |
| `warp_endpoint` | `""` یا `162.159.193.5:2408` | پین دستی endpoint |
| `warp_verified_loc` | `DE` | آخرین `loc` تأییدشده |
| `warp_verified_at` | epoch ms | تازگی تأیید (برای نشان «تأییدشده») |
| `warp_route` | `wireguard`/`masque_h3`/`masque_h2`/`warpinwarp`/`worker` | نشان مسیر روی کارت خانه |
| `warp_active` | bool | پرچم سرویس (مثل `l2tp_active`) |

## ۶. رشته‌های جدید (هر دو زبان، الگوی `bs_` — ۱۳ رشته)

| کلید | فارسی | انگلیسی |
|---|---|---|
| `bs_protocol_warp` | WARP | WARP |
| `bs_protocol_warp_desc` | اتصال به شبکهٔ کلادفلر؛ می‌توانی کشور خروجی را هم انتخاب کنی. | Connects through Cloudflare; you can also pick the exit country. |
| `bs_warp_countries_title` | کشور خروجی WARP | WARP exit country |
| `bs_warp_country_auto` | خودکار — نزدیک‌ترین سالم | Auto — closest healthy |
| `bs_warp_verified` | تأییدشده | Verified |
| `bs_warp_unverified` | نامشخص | Not checked |
| `bs_warp_verify_failed` | تأیید نشد | Not confirmed |
| `bs_warp_endpoints` | %1$d endpoint | %1$d endpoints |
| `bs_warp_scan_running` | در حال تست کشورها… | Testing countries… |
| `bs_warp_auto_endpoint` | انتخاب خودکار endpoint | Pick an endpoint automatically |
| `bs_warp_no_country` | کشوری انتخاب نشده | No country selected |
| `bs_warp_route` | مسیر: %1$s | Route: %1$s |
| `bs_qr_unavailable_warp` | برای WARP آدرسی برای اشتراک‌گذاری نیست | There is no address to share for WARP |

## ۷. رفتارها و لبه‌هایی که باید رعایت شوند

1. **تغییر پروتکل در حال اتصال**: همان پیام موجود `bs_protocol_next` («سرویس جدید در اتصال بعدی اعمال می‌شود») — هیچ تونلی وسط کار کشته نمی‌شود.
2. **`verifyServerForService()`**: برای WARP باید بلافاصله `onSame()` کند و سرورِ SSTP/L2TPِ ذخیره‌شده را **پاک نکند**؛ وگرنه برگشت کاربر به SSTP سرورش را از دست می‌دهد.
3. **`showServerDialog()`** (ورود دستی host): برای WARP معنا ندارد؛ long-press کارت → دیالوگ توضیح کوتاه، نه فیلد host.
4. **QR — حذف نمی‌شود، فقط غیرفعال می‌شود**: دکمه/آیکن QR سر جایش می‌ماند. اگر پروتکل فعال `WARP` باشد، **غیرفعال** (خاکستری، `isEnabled = false`، با `alpha = 0.4f`) و با پیام کوتاه `bs_qr_unavailable_warp` می‌شود — چون چیزی برای اشتراک نیست: نه host/port، نه UUID. به‌محض انتخاب `SSTP` یا `L2TP` **دوباره فعال** می‌شود. وضعیت دکمه از `ProtocolSwitch.get()` خوانده می‌شود و در `onResume()` هم تازه‌سازی می‌شود (نه فقط `onCreate()`)، وگرنه برگشت از صفحهٔ کشور با پروتکل عوض‌شده دکمهٔ قدیمی را نگه می‌دارد. متن QR تولیدشده هم دست نمی‌خورد.
5. **مسیرهای ایران و برنامه‌های مستثنی**: همان `IranRanges` (excludeRoute) و `addDisallowedApplication` در `WarpVpnService`، بدون تغییر منطق.
6. **«برنامه‌های بدون VPN»** با WARP هم باید کار کند؛ تست دستی §۶ سند ۰۵ بند ۵.
7. **دو صفحهٔ انتخاب نباید قاطی شوند**: اگر کاربر برای WARP کشوری انتخاب کرده و بعد به SSTP برگردد، `server_list` قبلی دست‌نخورده می‌ماند.

## ۸. چک‌لیست F4 (فایل‌ها)

| فایل | تغییر |
|---|---|
| `app/src/main/java/kittoku/osc/Protocol.kt` | `Engine.WARP`، عضو `Protocol.WARP`، سه شاخه در `ProtocolSwitch` و `clearActive` |
| `app/src/main/java/kittoku/osc/activity/WarpCountryActivity.kt` (جدید) | صفحهٔ کشور/endpoint با همان چیدمان‌های موجود |
| `app/src/main/java/kittoku/osc/WarpBridge.kt` (جدید) | پوشش AAR + پرچم‌ها/وضعیت/لاگ (مثل `L2tpBridge`) |
| `app/src/main/java/kittoku/osc/service/WarpVpnService.kt` (جدید) | `VpnService` + `protect()` + foreground |
| `app/src/main/java/kittoku/osc/activity/MainActivity.kt` | `showFreeConfig()` شاخهٔ WARP، `verifyServerForService()` زودهنگام برگردد، `showServerDialog()` پیام WARP، `EXTRA_*` نتیجهٔ کشور |
| `app/src/main/java/kittoku/osc/activity/MainActivity.kt` | … , QR: `isEnabled = ProtocolSwitch.get() != Protocol.WARP` و تازه‌سازی همین پرچم در `onResume()` |
| `app/src/main/java/kittoku/osc/fragment/HomeFragment.kt` | `tvAddress`/`tvPing`/`tvFlag` برای WARP + نشان مسیر |
| `app/src/main/res/values*/…strings.xml` | ۱۳ رشتهٔ بند ۶ (fa + en) |
| `app/src/main/res/raw/warp_endpoints.json` | نسخهٔ همراه اپ (اولین اجرا بدون شبکه) |
| `app/src/main/AndroidManifest.xml` | سرویس `WarpVpnService` با `BIND_VPN_SERVICE` و `foregroundServiceType` |

## ۹. آنچه عمداً تغییر نمی‌کند

لیست سرورهای رایگان و تست پینگ SSTP/L2TP، دیالوگ ورود دستی سرور، QR (که در حالت WARP فقط غیرفعال می‌شود و حذف نمی‌شود)، آپدیت و اخبار. WARP یک مسیر جدید در کنار دو مسیر موجود است، نه بازنویسی آن‌ها.

</div>
