<div dir="rtl">

# ۰۶ — نقشهٔ راه تحویل و ادغام

## ۱. ترتیب تحویل ماژول‌ها

**تصمیم شما: فقط اندروید.** برش عمودی اندروید (اولین نسخهٔ قابل استفاده) قبل از MASQUE می‌آید؛ دسکتاپ از دامنه خارج است. هر مرحله قابل اجرا، قابل تست و قابل بازبینی است؛ مرحلهٔ بعد بدون سبز شدن معیار پذیرش قبلی شروع نمی‌شود.

### F2 — اسکلت هسته + هویت + ثبت‌نام (بدون تونل)

- `warp-core/go.mod`, `cmd/banafsh-warp`, `internal/{config,identity,register,logx}`
- دستورها: `register`, `status`, `config compile|check`
- ذخیرهٔ `identity.json` (0600)، `reserved` از `client_id`، لیست نسخه‌های API
- **پذیرش:** U3–U7، I9، I10؛ اجرای واقعی `register` و دیدن `id/token/peer` در `status`
- **وضعیت: تحویل شد.** کد در `warp-core/` (کامیت `77f1102` و اصلاحات بعدی)، تست‌های واحد و بیلد سه‌سیستمی + کراس‌کامپایل اندروید در ورک‌فلو `warp-core` سبز است. دو باگ واقعی همین تست‌ها پیدا کردند: سرآمد QUIC (`mtu+45` نه `mtu+71`) و معنای «نسخهٔ API رفته» در برابر «پاسخ بد». `I9/I10` (سرور جعلی ۴۲۹/۴۰۱) در F3 با ماژول `engine`می‌آید.

### F3 — هستهٔ WireGuard + انتخاب کشور (تست روی هاست)

این مرحله دو نیمه دارد و عمداً جدا شده‌اند: نیمهٔ اول «تصمیم» است (کدام endpoint،
کدام کشور، چه ترتیبی، چه backoff) و هیچ سوکتی باز نمی‌کند؛ نیمهٔ دوم «سوکت» است.
هر دو نیمه باید سبز باشند تا پذیرش F3 داده شود.

- **F3a — ✅ تحویل شد: `internal/endpoints` + `internal/engine`**
  - `endpoints`: پارس `warp_endpoints.json` (لنیم به فیلد ناشناس، سخت‌گیر به مقدار)،
    ادغام `country_index`، کش با TTL (`endpoints.cache.json`)، seed pool از CIDR،
    score/رتبهٔ پایدار، فیلتر کشور/colo مسدود/cooldown، پورت‌های fallback،
    prober با سقف هم‌زمانی، و سه‌حالتهٔ کشور: `verified` / `mismatch` / `unknown`.
  - `engine`: `BuildChain` (حذف Worker بی‌پیکربندی)، `BackoffFor` (base×factorⁿ، سقف،
    چولهٔ ±jitter)، راندهای زنجیره با `stage_attempts`/`stage_timeout` دقیق،
    `max_consecutive_failures`، و دو قاعدهٔ API: **I9** (۴۲۹ → احترام به
    `Retry-After` با سقف، بدون حلقه) و **I10** (۴۰۱ → دقیقاً یک ثبت‌نام مجدد).
  - ۴۷ تست، همه بدون شبکه (`Handshaker`/`Tracer`/`Runner`/`Registrar` اینترفیس‌اند).
  - `devtool endpoints` و `devtool trace` برای بازرسی آفلاین.
- **F3b-1 — ✅ تحویل شد: `route/wireguard` (فقط handshake، بدون TUN)**
  - اولین وابستگی بیرونی: `golang.zx2c4.com/wireguard` (MIT، تگ `0.0.20250522`).
  - `probeTUN`: یک `tun.Device` بدون کرنل که **یک** بستهٔ IPv4/UDP به ۱.۱.۱.۱:۵۳ تحویل
    می‌دهد؛ وایرگارد با آن handshake را شروع می‌کند و بعد دستگاه زنده می‌ماند تا پاسخ
    برسد. یعنی L0 بدون TUN، بدون root و بدون VpnService.
  - `watchBind`: پوشش `conn.Bind` که initiation (نوع ۱) را می‌بیند و زمان می‌زند، و
    پاسخ (نوع ۲) را تشخیص می‌دهد؛ RTT از همین دو لحظه ساخته می‌شود.
  - `wireguard.Prober` = پیادهٔ `endpoints.Handshaker`؛ `devtool probe` برای اسکن واقعی.
  - تست کلیدی: **دو دستگاه wireguard-go روی loopback** — یکی نقش edge را بازی می‌کند —
    پس IPC، کلیدها، بستهٔ ساختگی و تشخیص handshake بدون هیچ شبکه‌ای آزموده می‌شوند.
  - **دو باگ واقعی که همین تست گرفت:** (۱) نسخهٔ pseudo قفل‌شده دو ساعت غلط بود
    (تایم‌استمپ کامیت `+0200` است و باید به UTC تبدیل شود) و بیلد را می‌شکست؛
    (۲) `watchBind.Close` با `sync.Once` نوشته شده بود، ولی wireguard-go بین
    `IpcSet`/`Up`/`Close` چند بار bind را می‌بندد و منتظر خروج receive routine می‌ماند —
    بستن «فقط یک‌بار» باعث می‌شد سوکت باز بماند و `Device.Close` برای همیشه معلق شود.
- **F3b-2 — ✅ تحویل شد: مسیر دادهٔ واقعی + trace داخل تونل**
  - `wireguard.Session` = دستگاهی که **بالا می‌ماند** (برخلاف پروب که یک handshake می‌گیرد و
    می‌رود)؛ `Tunnel`/`TunnelOpener` = نیمهٔ محلی مسیر داده: `tun.Device` + `DialFunc`.
  - مسیر هاست و CI روی `tun/netstack` (gVisor، Apache-2.0): یک `tun.Device` برای
    wireguard-go و یک dialer که TCP/UDP واقعی را از داخل تونل بیرون می‌برد — بدون TUN کرنل،
    بدون root و بدون VpnService. تگ بیلد `!android` تضمین می‌کند gVisor وارد AAR نشود؛
    اندروید همان `Tunnel` را با fd از `VpnService` می‌سازد (`tunnel_android.go`).
  - `wireguard.Tracer` = پیادهٔ `endpoints.Tracer` (L1): تونل را بالا می‌آورد، اول یک
    دیتاگرام UDP («warm») می‌فرستد تا handshake شروع شود و منتظر **همان** handshake
    می‌ماند (شکست سریع ~۴s به‌جای اتلاف کل بادجه)، بعد `verify_url` را داخل تونل
    می‌خواند و `cdn-cgi/trace` را پارس می‌کند. پراکسی محیط عمداً خاموش است وگرنه
    درخواست از بیرون تونل می‌رفت و همان چیزی را «تأیید» می‌کرد که باید رد می‌کرد.
  - `wireguard.Runner` = پیادهٔ `engine.Runner` برای مرحلهٔ `wireguard`: انتخاب endpoint،
    بالا آوردن مسیر داده، و اگر `verify_url` تنظیم شده باشد حکم `Judge`. **کشور غلط =
    شکست مرحله** (نه هشدار) تا موتور به تلاش بعدی برود و UI هیچ‌وقت پرچم تأییدنشده نشان ندهد.
    تونل سالم با `OnRoute` تحویل داده می‌شود؛ بدون مصرف‌کننده، بسته می‌شود (اسکن مرحله).
  - `devtool probe -trace`: بعد از L0، سه endpoint سریع‌تر اسکن L1 می‌شوند و
    `loc/colo/warp` + حکم چاپ می‌شود.
  - ۵ تست جدید (کل ۱۰۴): **مسیر دادهٔ کامل روی loopback** (دو دستگاه wireguard-go، دو
    netstack، درخواست HTTP داخل تونل، trace پارس‌شده و حکم DE/NL)، تحویل تونل و استفادهٔ
    بعدی از آن، شکست سریع روی endpoint خاموش، و پارس/رد پاسخ با dialer جعلی.
  - **نکته‌ای که تست گرفت:** چند handshake پشت‌سرهم از یک آدرس در چند میلی‌ثانیه
    «اتصال مجدد» نیست و پیاده‌سازی مرجع حق دارد آن را throttle کند؛ تست حالا برای هر
    حالت یک edge مستقل می‌سازد، تا شکست، همان حالت را نام ببرد.
  - **باقی‌ماندهٔ F3b:** اجرای واقعی روی شبکه (L0/L1 در ایران) و اتصال `engine` به
    `Runner` در `cmd/devtool` (دستور `connect`) — این‌ها در F4 با AAR مصرف می‌شوند.
- **پذیرش (روی F3b):** I1, I3, I7, I15, I17؛ اتصال واقعی + `warp=on` در trace؛
  `country: DE` با گزارش `تأییدشده/تأییدنشده`

### F4 — برش عمودی اندروید (اولین خروجی کاربر)

- **رابط کاربری طبق `07-android-ui.md`**: عضو سوم `Protocol.WARP` در همان دیالوگ پروتکل؛ همان کارت «سرور» در خانه برای WARP صفحهٔ **کشور خروجی** را باز می‌کند (`WarpCountryActivity` با همان چیدمان‌های موجود)؛ نشان «تأییدشده/نامشخص/تأیید نشد» از trace؛ ردیف «خودکار» همیشه اول
- `gomobile bind` → `warp-core.aar` در `app/libs`
- `WarpVpnService` (fd + `protect()`)، `WarpBridge`، `Protocol.WARP`، چیپ کشور، نشان مسیر، صفحهٔ لاگ
- رشته‌های `values/` و `values-fa/`، آیکن/وضعیت، foreground service
- **پذیرش:** چک‌لیست `05-test-plan.md` §۶ بندهای ۱، ۳، ۴، ۵، ۶، ۷ + APK نصب‌شده روی گوشی با WARP/WG و بدون رگرسیون SSTP/L2TP
- **پیشرفت:** AAR (`warp-android-aar.yml`، و ساخت همان AAR داخل `main.yml` تا APK تک‌دکمه‌ای بماند) ✅؛
  `WarpCore.kt` تنها جایی که کلاس‌های تولیدشده را لمس می‌کند ✅؛ `WarpVpnService` با fd از `detachFd()`،
  `VpnService.protect` برای سوکت‌های wireguard-go، trace از داخل تونل + `JudgeTrace` ✅؛ `Protocol.WARP`
  در همان سوییچ اتصال ✅. **باقی‌مانده:** صفحهٔ کشور خروجی (`WarpCountryActivity`)، نشان
  تأیید/نامشخص روی کارت خانه، صفحهٔ لاگ

### F5 — MASQUE (H3 + H2) + سوئیچ خودکار

- `internal/route/masque` روی `connect-ip-go` + `quic-go`؛ enroll دو مرحله‌ای
- افزودن `masque_h3`/`masque_h2` به زنجیره و `ErrUDPBlocked` برای پرش سریع
- **پذیرش:** I2, I4, U21, U22 + اتصال واقعی هر دو ترانسپورت (روی اندروید هم)

### F6 — WARP-in-WARP + Fragment + سهمیه

- `route/warpinwarp` (bind روی netstack بیرونی)، `wgobfs` (split/awg)، `quota`
- **پذیرش:** I8, I11, I12, I13

### F7 — مسیر Worker (کلاینت مینیمال خودمان)

- `internal/route/worker` (VLESS/Trojan، WS، uTLS، splitConn)، چرخش نمونه‌ها
- **پذیرش:** I5, U15, U16 + اتصال به Worker خودتان. پلن ب (`xray-core`) فقط اگر این مرحله به بن‌بست بخورد.

### خارج از دامنه

Linux/Windows/`wintun.dll`، حالت SOCKS5 دسکتاپ و IPC — همه حذف شدند. اگر روزی لازم شد، همان هسته بدون تغییر منطق دوباره بسته‌بندی می‌شود.

## ۲. ادغام در اپ اندروید — فایل‌های دقیق

| فایل | تغییر |
|---|---|
| `app/libs/warp-core.aar` | خروجی `gomobile bind` (آرتیفکت CI) |
| `app/build.gradle` | `implementation files('libs/warp-core.aar')` (بدون هیچ وابستگی GPL) |
| `app/src/main/java/kittoku/osc/warp/WarpController.kt` | پوشش Kotlin روی AAR: تبدیل JSON، ترد پس‌زمینه، نگاشت callback → prefs |
| `app/src/main/java/kittoku/osc/service/WarpVpnService.kt` | `VpnService` جدید: `establish()` → fd → `Controller.Start`، foreground + notification، `protect` |
| `app/src/main/java/kittoku/osc/WarpBridge.kt` | مثل `L2tpBridge`: پرچم `banafsh_ui.warp_active`، `HOME_STATUS`، بازاتصال بعد از تغییر شبکه، فایل لاگ |
| `app/src/main/java/kittoku/osc/Protocol.kt` | `Engine.WARP` + `Protocol.WARP("warp", …, "warp", R.string.bs_protocol_warp, …)`؛ شاخه‌های `ProtocolSwitch.{running,stop,start}` و `clearActive` |
| `app/src/main/java/kittoku/osc/activity/ServerLists.kt` | `when (protocol)` → برای WARP لیست سرور نداریم؛ به‌جای آن `warp_endpoints.json` از همان **میرورهای موجود** (`raw.githubusercontent`, jsdelivr, api.github) خوانده می‌شود |
| `app/src/main/java/kittoku/osc/activity/MainActivity.kt` + `fragment/HomeFragment.kt` | چیپ انتخاب کشور، نشان مسیر (`WG/MASQUE/WARP-in-WARP/Worker`)، وضعیت `تأییدشده` |
| `app/src/main/java/kittoku/osc/activity/WarpLogActivity.kt` (جدید) | نمایش ۲۰۰ خط آخر لاگ با `logx.Tail` (بدون خواندن فایل در هر فریم) |
| `app/src/main/AndroidManifest.xml` | `<service …WarpVpnService android:permission="android.permission.BIND_VPN_SERVICE" android:foregroundServiceType="specialUse">` + `<property android:name="android.app.PROPERTY_SPECIAL_USE_FGS_SUBTYPE" …>` |
| `app/src/main/res/values/warp_strings.xml` + `values-fa/warp_strings.xml` | رشته‌های جدید به هر دو زبان (نام‌گذاری `bs_…` مطابق بقیه) |
| `app/src/main/res/xml/*` | در صورت نیاز، تنظیمات WARP در صفحهٔ Settings (کشور پیش‌فرض، fragment، حالت) |

نکات ادغام:

1. **`protect()` اجباری است** — `Controller.NewController(dataDir, protector, listener)`؛ بدون آن، سوکت‌های UDP داخل تونل می‌افتند و اتصال برقرار نمی‌شود.
2. مسیرهای ایران با همان `IranRanges` (روی `Builder.excludeRoute` برای API 33+، وگرنه فهرست مکمل) و برنامه‌های مستثنی با `addDisallowedApplication`.
3. `Builder.addAddress("172.16.0.2/32")` + `addDnsServer("1.1.1.1")` + `setMtu(1280)`.
4. اگر `establish()` شیء `null` برگرداند (کاربر اجازه نداده)، وضعیت باید `disconnected` با پیام روشن شود، نه گیر کردن در «connecting».
5. پس از هر قطع شبکه (`NetworkObserver` موجود) `WarpBridge` یک تلاش کامل زنجیره می‌دهد.
6. هیچ کد GPL وارد اپ نمی‌شود؛ `THIRD_PARTY_NOTICES.md` (MIT/Apache/BSD + usque) اضافه شود.

## ۳. CI و ساخت

| ورک‌فلو | نقش |
|---|---|
| `warp-core-unit.yml` | vet/lint/unit روی سه GOOS |
| `warp-core-integration.yml` | netns + nftables + netem (روی رانر اوبونتو با `sudo`) |
| `warp-android-aar.yml` | Go + NDK + `gomobile bind` → آرتیفکت `warp-core.aar` |
| `build-apk.yml` (موجود) | قبل از `./gradlew assembleDebug` آرتیفکت AAR را دانلود و در `app/libs` بگذارد |

نکتهٔ سندباکس: در محیط توسعهٔ فعلی نه Go هست نه Android SDK و دسترسی به `proxy.golang.org` وجود ندارد؛ پس کد مرحلهٔ ۲ **اینجا کامپایل نمی‌شود** و اعتبارسنجی واقعی در همین ورک‌فلوها انجام می‌شود. اسناد/کانفیگ/schema این مرحله همین‌جا اعتبارسنجی شده‌اند (JSON Schema + YAML).

## ۴. ریسک‌ها و پاسخ

| ریسک | احتمال | اثر | پاسخ |
|---|---|---|---|
| API ثبت‌نام کلادفلر عوض شود | بالا (تجربهٔ v0a2158→v0a5641) | اتصال کامل بخوابد | لیست نسخه در کانفیگ + به‌روزرسانی از راه دور + تست قراردادی با fixture |
| WARP در ایران اصلاً کار نکند (UDP بسته / IP بلاک) | متوسط | مسیر WG/H3 بی‌فایده | MASQUE روی TCP 443 + مسیر Worker + پیام روشن به کاربر |
| مسدود بودن `*.workers.dev` | متوسط | مسیر Worker از کار بیفتد | پشتیبانی از دامنهٔ سفارشی روی Worker + امکان تنظیم SNI |
| کشور خروج با خواستهٔ کاربر نخواند | بالا | نارضایتی | تأیید با trace + نمایش صریح «تأییدنشده» + `on_verify_fail` |
| MASQUE فقط با edge ثبت‌شده کار کند | بالا | «انتخاب کشور» برای MASQUE بی‌معنا | مستندسازی + گزینهٔ ثبت‌نام دوباره + حالت آزمایشی anycast |
| Fragment سمت سرور تحمل نشود | متوسط | handshake شکست بخورد | بادجه + `auto_disable_after` + پیش‌فرض `split` با امکان `off` |
| حجم AAR/APK | متوسط | نصب سنگین‌تر | `-s -w`، فقط `arm64-v8a` (+`armeabi-v7a`)، بیلد جدا برای مسیر Worker |
| مصرف باتری/keepalive | کم | شکایت کاربر | keepalive ۲۵s، idle timeout، اندازه‌گیری در F7 |
| شرایط استفادهٔ Cloudflare (ثبت‌نام خودکار) | متوسط | ریسک حقوقی/مسدودی | تذکر در UI/README، بدون ادعای رسمی بودن، بدون فروش سرویس |

## ۵. تصمیم‌های تأییدشده (بر اساس پاسخ شما)

| موضوع | تصمیم | اثر روی طرح |
|---|---|---|
| مسیر Worker | **کلاینت مینیمال خودمان** روی `utls` (MIT). `xray-core` فقط پلن ب در صورت شکست | `02-libraries.md` بند ۲ و `04-pseudocode.md` §۸؛ نبود وابستگی سنگین در هسته |
| ترتیب تحویل | **اندروید اول، فقط اندروید** | ترتیب F2–F7 در بند ۱؛ AAR و `WarpVpnService` در F4 |
| معنای «کشور» | **فقط «تأییدشده با trace»**؛ بدون trace هیچ برچسب کشوری ادعا نمی‌شود | قاعدهٔ اعتبارسنجی: اگر `country ≠ auto` باشد، `verify_egress` باید `true` باشد (وگرنه خطا). در UI تا لحظهٔ تأیید، «نامشخص» نمایش داده می‌شود |
| `fragment` | پیش‌فرض `enabled: true`, `strategy: split`, `auto_disable_after: 2` | همان مقادیر نمونهٔ کانفیگ؛ قابل خاموش‌کردن |
| دامنهٔ پلتفرم | **فقط اندروید** | حذف F8 (دسکتاپ/ویندوز/wintun/IPC)؛ `devtool` فقط ابزار تست CI |

## ۶. آنچه در مرحلهٔ ۲ ساخته شد/می‌شود

```
warp-core/
├── go.mod
├── cmd/banafsh-warp/main.go          # register | status | scan | config | run
├── mobile/controller.go              # سطح gomobile (Start/Stop/Status/SetCountry/Scan)
├── internal/config/                  # load, validate, schema
├── internal/identity/                # curve25519 + p256 + store (0600)
├── internal/register/                # /reg, enroll، نسخه‌های API، خطاها
├── internal/endpoints/               # directory, health, trace, score
├── internal/engine/                  # state machine + backoff + status
├── internal/route/{wireguard,masque,warpinwarp,worker}
├── internal/route/wgobfs/            # split.go, junk.go
├── internal/datapath/                # tun, netstack, socks
├── internal/quota/
├── internal/logx/
└── testdata/                         # fixture پاسخ‌های API (بدون توکن واقعی)
```

هر مرحله در یک کامیت مستقل روی شاخهٔ جاری، با پیام `warp: <stage> <module>`، تا بازبینی ساده باشد.

</div>
