<div dir="rtl">

# ۰۳ — ساختار کانفیگ

## ۱. قواعد کلی

- **قالب قانونی: JSON** (چون هم Go و هم Kotlin با آن ساده کار می‌کنند و schema دارد). YAML فقط قالب نوشتن دستی است و با `banafsh-warp config compile -f warp.yaml -o warp.json` به JSON تبدیل می‌شود.
- `warp.config.schema.json` (JSON Schema 2020-12) مرجع اعتبارسنجی است؛ `internal/config/validate.go` همان قواعد را **دستی** هم بررسی می‌کند (برای پیام خطای فارسی/انگلیسی و پیام‌های دقیق‌تر).
- هر فیلد ناشناخته = خطا (strict)، تا غلط تایپی بی‌صدا نادیده نماند.
- فیلدهای خالی/`null` = «پیش‌فرض».
- در اندروید، همین JSON در `SharedPreferences` (کلید `warp_config_json`) نگه داشته می‌شود؛ برای اشکال‌زدایی می‌توان آن را به `<filesDir>/warp.json` هم نوشت. مسیر دادهٔ خودِ هسته از `Controller.NewController(dataDir, …)` می‌آید.

## ۲. فیلدهایی که خواسته شده بود

```yaml
country: DE          # کد ISO-3166-1 alpha-2 | "auto"
mode: auto           # auto | wireguard | masque | warpinwarp | worker
fragment:
  enabled: true
  strategy: split    # off | split | awg
fallback_chain:      # ترتیب تلاش در حالت auto
  - warpinwarp
  - wireguard
  - masque_h3
  - masque_h2
  - worker
```

- `country: auto` → نزدیک‌ترین/کم‌تأخیرترین endpoint سالم، بدون تأیید کشور.
- `country: XX` → فقط کاندیدهای همان کشور؛ اگر هیچ‌کدام تأیید نشد، مطابق `endpoints.on_verify_fail` رفتار می‌شود (`fallback_auto` پیش‌فرض).
- `mode` غیر از `auto` یعنی «فقط همین مسیر»، و `fallback_chain` نادیده گرفته می‌شود (برای تست و اشکال‌زدایی).

## ۳. جدول فیلدها

### `identity`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `data_dir` | string | پلتفرمی | محل `identity.json`, `endpoints.cache.json`, `quota.json`, `logs/` |
| `auto_reregister_on_401` | bool | `true` | اگر توکن منقضی شد، دستگاه تازه ثبت شود |
| `reuse` | bool | `true` | اگر هویت موجود بود، دوباره ثبت‌نام نکن (هر ثبت‌نام یک دستگاه مصرف می‌کند) |

### `warp.registration`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `api_base` | string | `https://api.cloudflareclient.com` | |
| `api_versions` | []string | `["v0a5641","v0a4471","v0a2158"]` | به ترتیب امتحان می‌شوند |
| `user_agent` | string | `WARP for Android` | برای همهٔ نسخه‌ها |
| `client_version` | string | `a-6.38.9-5641` | باید با `api_versions[0]` هم‌خوان باشد |
| `device_model` | string | `PC` | |
| `locale` | string | `en_US` | |
| `timeout_ms` | int | `20000` | |
| `register_backoff` | object | `{base_ms: 2000, max_ms: 120000, jitter: 0.2}` | روی 429/5xx |

### `warp.wg`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `mtu` | int | `1280` | WARP با ۱۲۸۰ امن است؛ بالاتر = PMTU risk |
| `reserved` | [3]byte \| null | `null` | از `config.client_id` (base64 → ۳ بایت)؛ بعضی دستگاه‌ها بدون آن handshake نمی‌گیرند |
| `keepalive_s` | int | `25` | |
| `handshake_timeout_ms` | int | `3000` | آستانهٔ سوئیچ به مسیر بعدی |
| `use_ipv6_endpoint` | bool | `false` | |

### `warp.masque`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `sni` | string | `consumer-masque.cloudflareclient.com` | قابل تغییر (شبکه‌های SNI-فیلتر) |
| `connect_uri` | string | `https://cloudflareaccess.com` | مقدار `:authority` در extended CONNECT |
| `transport` | []string | `["h3","h2"]` | ترتیب تلاش |
| `mtu` | int | `1280` | |
| `initial_packet_size` | int | `1350` | باید ۱۳۵۰ باشد؛ حداقل `mtu + 45` |
| `connection_id_length` | int | `20` | جلوگیری از `PROTOCOL_VIOLATION` |
| `pin_endpoint_key` | bool | `true` | pinning کلید عمومی edge از پاسخ enroll |
| `idle_timeout_s` | int | `60` | |
| `allow_anycast_scan` | bool | `false` | آزمایشی: امتحان edgeهای دیگر (معمولاً `access denied`) |

### `endpoints`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `source` | `auto`\|`directory`\|`manual` | `auto` | `auto` = کش → دایرکتوری → آدرس ثبت‌نام |
| `directory_urls` | []string | ۴ میرورِ مخزن (raw.githubusercontent، jsDelivr، testingcf، api.github) | به ترتیب امتحان می‌شوند؛ `raw.githubusercontent` در ایران معمولاً بسته است |
| `directory_url` | string | — | شکل کوتاه قدیمی (یک آدرس)؛ اگر هر دو بیایند، اول این و بعد بقیهٔ `directory_urls` |
| `directory_ttl_hours` | int | `24` | |
| `manual` | []`ip:port` | `[]` | دستی |
| `ports` | []int | `[2408,500,1701,4500]` | ترتیب fallback پورت |
| `probe` | object | `{mode:"handshake", concurrency:16, timeout_ms:2000}` | `handshake` = فقط handshake WG؛ `trace` = تونل کامل + trace (گران) |
| `verify_egress` | bool | `true` | تأیید کشور با `cdn-cgi/trace` |
| `verify_url` | string | `https://www.cloudflare.com/cdn-cgi/trace` | fallback: `https://1.1.1.1/cdn-cgi/trace` با هدر Host |
| `on_verify_fail` | `fallback_auto`\|`fail` | `fallback_auto` | |
| `cache_ttl_minutes` | int | `360` | |

### `fragment`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `enabled` | bool | `false` | پیش‌فرض خاموش: فقط وقتی لازم است |
| `strategy` | `off`\|`split`\|`awg` | `split` | |
| `split.at_bytes` | int | `40` | نقطهٔ شکستن دیتاگرام handshake (۱۲۸ بایت اول) |
| `split.delay_ms` | int | `2` | |
| `split.only_handshake` | bool | `true` | فقط ۳ دیتاگرام اول |
| `split.auto_disable_after` | int | `2` | اگر با split دو handshake پشت‌سرهم شکست خورد، خودکار خاموش شود |
| `awg.junk_packets` | int | `3` | تعداد بستهٔ زبالهٔ قبل از handshake |
| `awg.junk_min/max` | int | `40`/`120` | اندازهٔ تصادفی |
| `tls_split_for_worker` | bool | `true` | شکستن ClientHello در مسیر Worker (این یکی اثبات‌شده است) |

### `engine`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `stage_timeout_ms` | map | `{warpinwarp:8000, wireguard:5000, masque_h3:6000, masque_h2:8000, worker:8000}` | بودجهٔ هر مرحله |
| `stage_attempts` | map | همه `1` (به‌جز worker: `2`) | |
| `backoff` | object | `{base_ms:1000, factor:2, max_ms:60000, jitter:0.2}` | |
| `max_consecutive_failures` | int | `8` | بعد از آن وضعیت `Failed` و توقف تا اقدام کاربر |
| `degraded` | object | `{loss_pct:20, window_s:30, min_down_kbps:64, hold_s:60}` | آستانهٔ `Degraded` |

### `worker`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `enabled` | bool | `false` | بدون Worker تنظیم‌شده، این مرحله از زنجیره حذف می‌شود |
| `instances` | []object | `[]` | چند Worker برای چرخش سهمیه |
| `instances[].url` | string | — | `wss://name.workers.dev/ws` |
| `instances[].protocol` | `vless`\|`trojan` | `vless` | |
| `instances[].uuid` / `.password` | string | — | `uuid` برای VLESS، `password` برای Trojan |
| `instances[].path` | string | `/ws` | |
| `instances[].sni` | string | — | معمولاً همان دامنهٔ Worker |
| `instances[].daily_requests` | int | `90000` | سقف نرم (سقف رایگان ۱۰۰k) |

### `quota`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `enabled` | bool | `true` | |
| `daily_bytes` | int | `0` | `0` = بی‌سقف |
| `rotate_after_failures` | int | `3` | |
| `cooldown_minutes` | int | `30` | endpoint ردشده تا این مدت پیشنهاد نمی‌شود |
| `signals` | []string | `["http_429","ws_close_1015","throughput_floor","trace_verify_fail"]` | |

### `dns`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `mode` | `through_tunnel`\|`system` | `through_tunnel` | DNS از داخل تونل به 1.1.1.1 |
| `servers` | []string | `["1.1.1.1","1.0.0.1"]` | |
| `bootstrap` | []string | `["1.1.1.1","9.9.9.9"]` | برای resolve دامنهٔ Worker/دایرکتوری (DoH اختیاری) |

### `routing`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `bypass_iran` | bool | `true` | مثل رفتار فعلی اپ با `IranRanges` |
| `bypass_private` | bool | `true` | `10/8`, `172.16/12`, `192.168/16`, `127/8`, `fe80::/10` |
| `excluded_apps` | []string | `[]` | فقط اندروید (همان فهرست «برنامه‌های بدون VPN») |
| `bypass_endpoint_ips` | bool | `true` | ترافیک خود endpoint بیرون از تونل |

### `log`
| فیلد | نوع | پیش‌فرض | توضیح |
|---|---|---|---|
| `level` | `error`\|`warn`\|`info`\|`debug`\|`trace` | `info` | |
| `file` | string | `<data_dir>/logs/warp.log` | |
| `max_files` / `max_size_mb` | int | `5` / `1` | |
| `redact` | bool | `true` | کلید/توکن/UUID هرگز نوشته نشوند |
| `console` | bool | `false` | فقط ابزار دِو/CI (`logcat` جایش را نمی‌گیرد) |

## ۴. قواعد اعتبارسنجی (خلاصه)

1. `version` باید `1` باشد.
2. `country` = `auto` یا دقیقاً دو حرف بزرگ موجود در دایرکتوری.
3. `mode` ∈ مجموعهٔ مجاز؛ اگر `mode` ≠ `auto` باشد و مسیرش در `warp` غیرفعال باشد (مثلاً `worker` بدون `worker.enabled`) → خطای صریح.
4. هر آیتم `fallback_chain` باید یکتای معتبر باشد. آیتمی که مسیرش غیرفعال است (`worker` بدون `worker.enabled`/نمونهٔ سالم، `awg` بدون بیلد) **از زنجیره حذف می‌شود** و هشدار ثبت می‌شود؛ اگر زنجیره بعد از حذف خالی شود → خطا.
5. `mtu` بین `1080` و `1420`؛ `mtu` مسیر WARP-in-WARP حداکثر `outer_mtu - 60`.
6. `masque.initial_packet_size` ≥ `masque.mtu + 45` (۲۰ بایت CID + ۴ بایت packet number + ۱۶ بایت AEAD + ~۵ بایت capsule) وگرنه **خطا**: بستهٔ کامل تونل در یک دیتاگرام QUIC جا نمی‌شود (باگ «تونل باز، داده‌ی بی‌پاسخ»).
7. `endpoints.ports` نباید خالی باشد؛ حداکثر ۱۶ پورت. `endpoints.directory_urls` حداکثر ۸ آدرس و هر کدام `http(s)://` (تکرار حذف می‌شود).
8. `fragment.strategy=awg` نیازمند `enabled: true` و پشتیبانی بیلد (`-tags awg`) است.
9. ناشناخته‌ها خطا؛ `null` = پیش‌فرض.
10. هیچ فیلدی از نوع secret نباید در لاگ چاپ شود (تست‌شده در `05-test-plan.md`).
11. اگر `country ≠ auto` باشد، `endpoints.verify_egress` باید `true` باشد وگرنه خطا. دلیل: در UI برچسب «کشور» فقط با تأیید `cdn-cgi/trace` نمایش داده می‌شود و بدون تأیید، ادعای کشور ممنوع است.

## ۵. نمونهٔ کامل

- [`warp.config.example.yaml`](warp.config.example.yaml) — نسخهٔ قابل‌ویرایش دستی با توضیح.
- [`warp.config.example.json`](warp.config.example.json) — همان محتوا به‌صورت JSON (قالب قانونی).
- [`warp.config.schema.json`](warp.config.schema.json) — Schema برای اعتبارسنجی ویرایشگر/CI.
- [`warp-endpoints.example.json`](warp-endpoints.example.json) — قالب دایرکتوری endpoint (نمونه‌ای و **بدون ادعای صحت**؛ مقادیر واقعی از `scan` می‌آید).

</div>
