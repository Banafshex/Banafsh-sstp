<div dir="rtl">

# ۰۴ — شبه‌کد ماژول‌ها

کدها به سبک Go نوشته شده‌اند (زبان هدف مرحلهٔ ۲). هرجا کتابخانه‌ای کار انجام می‌دهد، نام تابع واقعی کتابخانه آمده تا در پیاده‌سازی گم نشویم.

## ۱. ثبت‌نام دستگاه WireGuard

```go
// internal/register/register.go
type Device struct {
    ID        string    // "id" از پاسخ
    Token     string    // Bearer برای تماس‌های بعدی
    PeerPub   string    // config.peers[0].public_key
    Endpoint  string    // "162.159.193.x:2408" (پورت 0 → 2408)
    Ports     []int     // endpoint.ports (اگر بود)
    IPv4, IPv6 string   // config.interface.addresses
    Reserved  [3]byte   // base64-decode(config.client_id)[:3]
    CreatedAt time.Time // ثبت‌نام‌ها حدوداً ۹۰ روز عمر دارند
}

func (c *Client) Register(ctx context.Context, id *Identity) (*Device, error) {
    body := map[string]any{
        "key":           id.PublicKeyB64(),   // curve25519، clamp استاندارد
        "key_type":      "curve25519",
        "tunnel_type":   "wireguard",
        "install_id":    randID(22),          // 22 کاراکتر [A-Za-z0-9]
        "fcm_token":     "",
        "tos":           time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
        "model":         c.cfg.DeviceModel,   // "PC" / "Android"
        "serial_number": randHex(8),
        "locale":        c.cfg.Locale,
    }
    hdr := map[string]string{
        "Content-Type":     "application/json; charset=UTF-8",
        "User-Agent":       c.cfg.UserAgent,       // "WARP for Android"
        "CF-Client-Version": c.cfg.ClientVersion,  // باید با نسخهٔ API هم‌خوان باشد
    }

    var lastErr error
    for _, ver := range c.cfg.APIVersions {          // v0a5641 → v0a4471 → v0a2158
        resp, err := c.postJSON(ctx, c.cfg.APIBase+"/"+ver+"/reg", hdr, body)
        if err != nil { lastErr = err; continue }    // خطای شبکه: نسخهٔ بعدی
        switch {
        case resp.Status == 200 || resp.Status == 201:
            return parseDevice(resp)                 // پورت 0 → 2408، reserved از client_id
        case resp.Status == 400, resp.Status == 403, resp.Status == 404, resp.Status == 405:
            // نسخهٔ API عوض شده؛ سراغ نسخهٔ بعدی
            lastErr = fmt.Errorf("%s: %s", ver, resp.ErrorText)
            continue
        case resp.Status == 429:
            return nil, RateLimited{RetryAfter: resp.Header.Get("Retry-After")}
        default:
            lastErr = fmt.Errorf("%s: http %d", ver, resp.Status)
        }
    }
    return nil, fmt.Errorf("registration failed: %w", lastErr)
}

// قواعد مهم در parseDevice:
//  1) endpoint.v4 ممکن است پورت 0 داشته باشد → 2408 (این کار را کلاینت رسمی هم می‌کند)
//  2) reserved از client_id ساخته می‌شود؛ بعضی دستگاه‌ها بدون آن handshake نمی‌گیرند
//  3) token و کلید خصوصی در identity.json با مجوز 0600 و هرگز در لاگ
```

پاسخ موفق (خلاصهٔ شکل واقعی):

```json
{
  "id": "…", "token": "…", "warp_enabled": true,
  "config": {
    "client_id": "…base64…",
    "peers": [{"public_key": "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=",
               "endpoint": {"v4": "162.159.193.5:0", "v6": "[2606:4700:100::a29f:c005]:0",
                            "host": "engage.cloudflareclient.com:2408"}}],
    "interface": {"addresses": {"v4": "172.16.0.2", "v6": "2606:4700:110:8xxx::"}}
  },
  "account": {"license": "…", "account_type": "free"}
}
```

## ۲. ثبت‌نام MASQUE (دو مرحله‌ای)

```go
// internal/register/enroll.go
// WARP اجازه نمی‌دهد دستگاه را مستقیم به‌صورت MASQUE ساخت:
// اول دستگاه WireGuard ساخته می‌شود، بعد به MASQUE تبدیل می‌شود.
func (c *Client) EnrollMASQUE(ctx context.Context, dev *Device, key *ecdsa.PrivateKey) (*MasqueDevice, error) {
    spki, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
    body := map[string]any{
        "key":         base64.StdEncoding.EncodeToString(spki), // DER SPKI
        "key_type":    "secp256r1",
        "tunnel_type": "masque",
    }
    resp := c.patchJSON(ctx, c.cfg.APIBase+"/"+c.ver+"/reg/"+dev.ID,
        authHeaders(dev.Token), body)                        // Authorization: Bearer <token>
    // پاسخ: peers[0].public_key به شکل PEM (کلید عمومی edge) — برای pinning
    //        peers[0].endpoint.v4 (مثلاً 162.159.198.7:0) + endpoint.ports
    //        interface.addresses.v4/v6
    return parseMasqueDevice(resp, key)
}

// گواهی کلاینت: self-signed P-256 روی همان کلید (edge عدم‌تطابق را با TLS alert رد می‌کند)
func clientCert(key *ecdsa.PrivateKey) tls.Certificate { /* x509.CreateCertificate(self-signed) */ }
```

## ۳. انتخاب endpoint بر اساس کشور + health-check سبک

```go
// internal/endpoints/select.go
type Candidate struct {
    IP      netip.Addr
    Port    int
    Proto   Proto        // wireguard | masque
    Country string       // ادعای دایرکتوری
    Loc     string       // کشور واقعیِ خروج (از trace)
    Colo    string       // دیتاسنتر Cloudflare (مثل FRA)
    RTT     time.Duration
    Loss    float64
    Score   float64
    VerifiedAt time.Time
}

func (s *Selector) Candidates(ctx context.Context, country string) ([]Candidate, error) {
    all := s.cache.Load()                                    // endpoints.cache.json
    if s.cache.Expired() {
        if fresh, err := s.dir.Fetch(ctx, s.cfg.DirectoryURL); err == nil {
            all = s.dir.Merge(all, fresh)                    // دایرکتوری فقط «ادعا» می‌آورد
            s.cache.Save(all)
        }
    }
    if len(all) == 0 {                                       // شبکه بسته / اولین اجرا
        all = s.seed.FromPools(s.cfg.SeedPools, s.cfg.Ports)  // CIDRهای WARP
        all = append(all, s.fromRegistration(dev))            // endpoint خود پاسخ ثبت‌نام
    }

    all = s.filter(all, func(c Candidate) bool {
        if country != "auto" && c.Country != country { return false }
        if s.quota.InCooldown(c.Key()) { return false }
        if s.cfg.BlockedColos.Has(c.Colo) { return false }    // مثل DME/LED/KJA
        return true
    })
    sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
    return all, nil
}

// health-check دو سطحی:
//  L0 «handshake»: فقط initiation بفرست و منتظر پیام نوع ۲ بمان (بدون تونل، ~۱ RTT)
//  L1 «trace»:    تونل کامل + GET verify_url → loc/colo/warp=on
func (s *Selector) Probe(ctx context.Context, cands []Candidate) []Candidate {
    sem := make(chan struct{}, s.cfg.Probe.Concurrency)
    out := make([]Candidate, len(cands))
    var wg sync.WaitGroup
    for i, c := range cands {
        wg.Add(1)
        go func(i int, c Candidate) {
            defer wg.Done(); sem <- struct{}{}; defer func() { <-sem }()
            pctx, cancel := context.WithTimeout(ctx, s.cfg.Probe.Timeout)
            defer cancel()
            if rtt, err := s.probeHandshake(pctx, c); err == nil {   // L0
                c.RTT, c.Loss, c.Score = rtt, 0, score(c)
                out[i] = c
            }
        }(i, c)
    }
    wg.Wait()
    return compact(out)
}

// تأیید کشور: فقط وقتی verify_egress روشن است و endpoint سالم داریم
func (s *Selector) Verify(ctx context.Context, c Candidate) (bool, error) {
    sess, err := s.route.WireGuard(ctx, c)      // تونل موقت
    if err != nil { return false, err }
    defer sess.Close()
    txt, err := sess.HTTPGet(ctx, s.cfg.VerifyURL)   // DNS از داخل تونل: 1.1.1.1
    if err != nil { return false, err }
    kv := parseTrace(txt)                            // key=value در هر خط
    c.Loc, c.Colo, c.VerifiedAt = kv["loc"], kv["colo"], time.Now()
    ok := kv["warp"] == "on" && (s.want == "auto" || kv["loc"] == s.want)
    s.cache.Update(c)
    return ok, nil
}
```

ترتیب تصمیم در حالت `country: DE` و `on_verify_fail: fallback_auto`:

1. کاندیدهای `country == DE` را با handshake می‌سنجیم (همه موازی، سقف ۱۶).
2. سه‌تای برتر را با trace تأیید می‌کنیم؛ اولین `loc == DE` برنده است.
3. اگر هیچ‌کدام `DE` نبود: پرتأخیرترین کم‌تأخیرترین کاندید سالم با پرچم `unverified` استفاده می‌شود، رویداد `country_unavailable` ثبت و در UI نشان داده می‌شود (بدون دروغ).
4. اگر هیچ کاندید سالمی نبود → مرحلهٔ بعدی زنجیره.

## ۴. handshake وایرگارد + ماژول Fragment

```go
// internal/route/wireguard/session.go
func newWG(ctx context.Context, cand Candidate, id *Identity, bind conn.Bind, mtu int) (*Session, error) {
    dev := device.NewDevice(tunDev, bind, device.NewLogger(level, "wg: "))
    dev.IpcSet(fmt.Sprintf(`private_key=%s
public_key=%s
endpoint=%s
allowed_ip=0.0.0.0/0
allowed_ip=::/0
persistent_keepalive_interval=%d`,
        hex(id.PrivateKey), hex(cand.PeerPubHex), cand.Addr().String(), keepalive))
    dev.Up()
    return &Session{dev: dev, bind: bind, done: make(chan struct{})}, nil
}

// تشخیص موفقیت handshake: پیام نوع ۲ از سمت سرور (۹۲ بایت). 
// (نخواندن handshake_time_sec از IpcGet کندتر و مبهم‌تر است)
func (b *watchBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
    fns, actual, err := b.inner.Open(port)
    for i := range fns {
        f := fns[i]
        fns[i] = func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
            n, err := f(packets, sizes, eps)
            if n > 0 && sizes[0] >= 4 && packets[0][0] == 2 /* handshake response */ {
                b.onHandshake()     // close(handshaked)
            }
            return n, err
        }
    }
    return fns, actual, err
}
```

```go
// internal/route/wgobfs/split.go — استراتژی split
// شکستن دیتاگرام anchor handshake به دو دیتاگرام.
// هشدار: WireGuard دیتاگرام را اتمیک می‌داند؛ تحمل سمت سرور باید تجربی تأیید شود.
// پس: بادجه دارد (فقط N دیتاگرام اول) و اگر handshake شکست خورد خودکار خاموش می‌شود.
type splitBind struct {
    inner  conn.Bind
    at     int              // مثلاً 40 بایت
    delay  time.Duration
    budget int32            // atomic
}

func (b *splitBind) Send(bufs [][]byte, ep conn.Endpoint) error {
    if atomic.LoadInt32(&b.budget) > 0 {
        for _, buf := range bufs {
            if len(buf) == 148 && buf[0] == 1 {          // handshake initiation
                atomic.AddInt32(&b.budget, -1)
                _ = b.inner.Send([][]byte{buf[:b.at]}, ep)
                time.Sleep(b.delay)                      // ۲ms
                return b.inner.Send([][]byte{buf[b.at:]}, ep)
            }
        }
    }
    return b.inner.Send(bufs, ep)
}
```

```go
// استراتژی awg (AmneziaWG): چند بستهٔ زبالهٔ تصادفی قبل از handshake
// + پارامترهای S1/S2/H1..H4 برای مخدوش‌کردن امضا.
// فقط وقتی بیلد با -tags awg ساخته شده باشد.
func (b *junkBind) Send(bufs [][]byte, ep conn.Endpoint) error {
    if b.pending.Swap(false) || isHandshakeInit(bufs[0]) {
        for i := 0; i < b.cfg.JunkPackets; i++ {
            n := b.cfg.JunkMin + rand.Intn(b.cfg.JunkMax-b.cfg.JunkMin)
            _ = b.inner.Send([][]byte{randBytes(n)}, ep)
        }
    }
    return b.inner.Send(bufs, ep)
}
```

برای مسیر Worker، «fragment» واقعی و اثبات‌شده در لایهٔ TLS است: اولین `Write` (که کل ClientHello را دارد) به دو تکهٔ TCP شکسته می‌شود.

```go
type splitConn struct{ net.Conn; at int; delay time.Duration; once bool }

func (c *splitConn) Write(p []byte) (int, error) {
    if !c.once && len(p) > c.at {           // اولین رکورد TLS = ClientHello
        c.once = true
        if _, err := c.Conn.Write(p[:c.at]); err != nil { return 0, err }
        time.Sleep(c.delay)
        if _, err := c.Conn.Write(p[c.at:]); err != nil { return len(p), nil /* نیمه‌کاره */ }
        return len(p), nil
    }
    return c.Conn.Write(p)
}
```

## ۵. MASQUE (HTTP/3 و HTTP/2)

```go
// internal/route/masque/session.go
// بستهٔ بیرونی: github.com/Diniboy1123/usque/api (نام مستعار usqueapi)
func Connect(ctx context.Context, dev *MasqueDevice, cfg MasqueCfg, transport string) (*Session, error) {
    tlsCfg := &tls.Config{
        Certificates:       []tls.Certificate{clientCert(dev.Key)},
        ServerName:         cfg.SNI,          // consumer-masque.cloudflareclient.com
        InsecureSkipVerify: true,             // زنجیرهٔ edge در ریشه‌های عمومی نیست
        NextProtos:         []string{"h3"},   // برای H2: []string{"h2"}
        CurvePreferences:   []tls.CurveID{tls.CurveP256, tls.CurveP384, tls.CurveP521},
        VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
            if !cfg.PinEndpointKey { return nil }
            cert, err := x509.ParseCertificate(raw[0])       // pinning SPKI از پاسخ enroll
            if err != nil { return err }
            if !cert.PublicKey.(*ecdsa.PublicKey).Equal(dev.EndpointPub) {
                return errors.New("edge public key mismatch")
            }
            return nil
        },
    }

    switch transport {
    case "h3":
        qc := &quic.Config{
            ConnectionIDLength: cfg.ConnectionIDLength, // 20 (پیش‌فرض 4 باعث PROTOCOL_VIOLATION می‌شود)
            InitialPacketSize:  cfg.InitialPacketSize,  // 1350
            MaxIdleTimeout:     time.Duration(cfg.IdleTimeoutS) * time.Second,
            KeepAlivePeriod:    20 * time.Second,
        }
        // usqueapi.ConnectTunnel (MIT) که روی connect-ip-go فورک‌شده سوار است:
        // extended CONNECT با :protocol=connect-ip + هدر capsule-protocol: ?1،
        // و بدنهٔ capsule نوع 0x00 **بدون Context ID** (انحراف Cloudflare از RFC 9484).
        cleanup, conn, resp, err := usqueapi.ConnectTunnel(ctx, tlsCfg, qc, cfg.ConnectURI,
                                                          dev.EdgeAddr("udp"), /*useHTTP2=*/ false)
        if err != nil { return nil, classify(resp, err) }   // 401/403/0x131 → پیام مشخص
        return &Session{cleanup: cleanup, ip: conn, mtu: cfg.MTU}, nil

    case "h2": // TCP 443 — تنها مسیر کارکننده وقتی UDP کاملاً بسته است
        // همان تابع، با useHTTP2=true: TLS 1.3 + ALPN h2 روی TCP، سپس CONNECT-IP
        cleanup, conn, resp, err := usqueapi.ConnectTunnel(ctx, tlsCfg, nil, cfg.ConnectURI,
                                                          dev.EdgeAddr("tcp"), /*useHTTP2=*/ true)
        if err != nil { return nil, classify(resp, err) }
        return &Session{cleanup: cleanup, ip: conn, mtu: cfg.MTU}, nil
    }
}
```

نکته‌های عملیاتی که در پیاده‌سازی باید رعایت شوند (همه از تجربهٔ usque/می‌هومو آمده‌اند):

- `initial_packet_size = 1350` وگرنه بستهٔ ۱۲۸۰ + سرآمد QUIC جا نمی‌شود و TLS ClientHello اول از همه دور ریخته می‌شود (تونل باز می‌شود، داده رد نمی‌شود).
- `ConnectionIDLength = 20`.
- پس از `PROTOCOL_VIOLATION` یک تلاش مجاز است.
- `access denied` (۰x۱۳۱) یعنی edge اشتباه: رکورد دستگاه به edge ثبت‌شده گره خورده است.

## ۶. WARP-in-WARP

```go
// internal/route/warpinwarp/session.go
func Open(ctx context.Context, outer, inner Candidate, id *Identity) (*Session, error) {
    // ۱) تونل بیرونی: netstack A
    outerDev, stackA := newWGWithNetstack(outer, id, protectBind(), mtuOuter=1280)
    if err := waitHandshake(ctx, outerDev, cfg.HandshakeTimeout); err != nil { return nil, err }

    // ۲) bind داخلی: هر دیتاگرام از داخل netstack A (یعنی از تونل بیرونی) بیرون می‌رود
    innerBind := connBindOverStack(stackA, mtuOuter - 80)   // dialUDP از stackA

    // ۳) تونل داخلی: netstack B، همان هویت (در صورت رد شدن: هویت دوم ثبت می‌شود)
    innerDev, stackB := newWGWithNetstack(inner, id, innerBind, mtuInner=1240)
    if err := waitHandshake(ctx, innerDev, cfg.HandshakeTimeout); err != nil {
        return nil, err
    }
    return &Session{Tun: stackB, devs: []*device.Device{innerDev, outerDev}}, nil
}
```

نکته‌ها:

- هر دو stack مستقل‌اند؛ تخصیص یکسان `172.16.0.2` تداخل ندارد.
- MTU داخلی باید کوچک باشد (`≤ 1240`) وگرنه بسته‌های داخلی در تونل بیرونی تکه‌تکه می‌شوند.
- هزینه: دو handshake و دو RTT اضافه — به همین دلیل `stage_timeout` این مرحله بزرگ‌ترین است (۸ ثانیه).
- اگر سرور با خطای «کلید تکراری» جواب داد، یک دستگاه دوم ثبت می‌شود (ماژول `identity` از `register` استفاده می‌کند).

## ۷. fallback خودکار (state machine + backoff نمایی)

```go
// internal/engine/machine.go
func (e *Engine) Run(ctx context.Context) {
    attempt := 0
    for {
        if err := ctx.Err(); err != nil { e.publish(Idle{}); return }

        chain := e.buildChain(e.cfg)              // مراحل غیرفعال حذف می‌شوند
        var last error
        for _, stage := range chain {
            budget := e.cfg.Engine.StageTimeout(stage)
            for try := 0; try < e.cfg.Engine.StageAttempts(stage); try++ {
                // نکته: handshake و تأیید خروج هر دو داخل یک بودجه‌اند
                sctx, cancel := context.WithTimeout(ctx, budget)
                sess, info, err := e.tryStage(sctx, stage)
                var loc string
                var ok bool
                if err == nil {
                    ok, loc = e.verify(sctx, sess)
                }
                cancel()
                if err != nil {
                    last = fmt.Errorf("%s: %w", stage, err)
                    e.log().Warn("stage.failed", "stage", stage, "err", err)
                    if errors.Is(err, ErrUDPBlocked) { break } // همین مرحله را رها کن
                    continue
                }
                if !ok {
                    sess.Close(); last = fmt.Errorf("%s: egress mismatch", stage)
                    continue
                }
                e.connected(stage, info, loc)     // ← انتشار وضعیت به UI
                e.supervise(ctx, sess)            // تا قطع شدن/افت کیفیت
                sess.Close()
                return                            // بعد از قطع، حلقه از نو
            }
        }

        attempt++
        if attempt >= e.cfg.Engine.MaxConsecutiveFailures {
            e.publish(Failed{Err: last}); return
        }
        d := backoff(e.cfg.Engine.Backoff, attempt)     // base*factor^n، سقف max، jitter ±20%
        e.publish(Backoff{Attempt: attempt, Delay: d, Err: last})
        select { case <-time.After(d): case <-ctx.Done(): return }
    }
}

// tryStage تنها جایی است که مسیرها به هم وصل می‌شوند:
func (e *Engine) tryStage(ctx context.Context, stage Stage) (*Session, Info, error) {
    switch stage {
    case StageWarpInWarp:
        outer, _ := e.selector.Best(ctx, e.cfg.Country)
        inner, _ := e.selector.Next(outer)                // کشور دیگر: تغییر colo
        return warpinwarp.Open(ctx, outer, inner, e.id)
    case StageWireGuard:
        c, err := e.selector.Best(ctx, e.cfg.Country); if err != nil { return nil, Info{}, err }
        return wireguard.Open(ctx, c, e.id)
    case StageMasqueH3, StageMasqueH2:
        return masque.Connect(ctx, e.masqueDev, e.cfg.Warp.Masque, transportOf(stage))
    case StageWorker:
        return worker.Open(ctx, e.quota.NextWorker(), e.cfg)
    }
    return nil, Info{}, ErrUnknownStage
}
```

جدول تصمیم (خلاصهٔ رفتار):

| وضعیت شبکه | مسیر واقعی | زمان تقریبی تا اتصال |
|---|---|---|
| UDP باز، DPI خفیف | `wireguard` (با fragment در صورت نیاز) | ۱–۲ ثانیه |
| UDP باز، WireGuard فیلتر | `masque_h3` | ۱–۳ ثانیه (QUIC handshake) |
| UDP ۲۴۰۸ throttle، ۴۴۳ باز | `wireguard` روی پورت ۵۰۰/۱۷۰۱/۴۵۰۰ یا `masque_h2` | ۲–۵ ثانیه |
| UDP کاملاً بسته | `masque_h2` (TCP 443)، سپس `worker` | ۲–۸ ثانیه |
| Worker هم مسدود | `Failed` با پیام روشن + لاگ محلی | — |

## ۸. مسیر Worker (VLESS/Trojan روی WebSocket)

```go
// internal/route/worker/client.go
func Open(ctx context.Context, inst WorkerInstance, cfg *Config) (*Session, error) {
    raw, err := net.Dialer{}.DialContext(ctx, "tcp", inst.HostPort())
    if err != nil { return nil, err }

    var c net.Conn = raw
    if cfg.Fragment.TLSSplitForWorker { c = &splitConn{Conn: raw, at: 1200, delay: 2 * time.Millisecond} }

    uconn := utls.UClient(c, &utls.Config{ServerName: inst.SNI, NextProtos: []string{"http/1.1"}},
        utls.HelloChrome_Auto)                        // fingerprint واقعی مرورگر
    if err := uconn.HandshakeContext(ctx); err != nil { return nil, err }

    ws, _, err := websocket.DialWithDialer(&websocket.Dialer{
        NetDial: func(_, _ string) (net.Conn, error) { return uconn, nil }, // TLS از قبل
    }, inst.URL, http.Header{"Host": {inst.SNI}})
    if err != nil { return nil, err }

    switch inst.Protocol {
    case "vless":
        // ver(1) | uuid(16) | addon_len(1)=0 | cmd(1)=1(TCP) | port(2) | atyp(1) | addr | payload
        // سپس: خواندن پاسخ ۲ بایتی؛ بعد جریان خام
    case "trojan":
        // sha224(password) هگز(56) | CRLF | cmd(1)=1 | atyp | addr | port | CRLF | payload
    }
    return &Session{Conn: streamOf(ws), mtu: 0}, nil
}
```

قیدهای واقعی: سقف رایگان Worker = ۱۰۰٬۰۰۰ درخواست در روز و محدودیت CPU؛ هر اتصال WS یک درخواست است (پس «درخواست» ≈ «اتصال»، نه «بایت»). Cloudflare `connect()` در Workers محدود است؛ Worker باید همان الگوی شناخته‌شدهٔ edgetunnel را پیاده کند و به TCP خام دسترسی کامل ندارد — به همین دلیل این مسیر **آخرین** مرحله است.

## ۹. مدیریت سهمیه

```go
// internal/quota/quota.go
type Counters struct {
    Day        string            // YYYY-MM-DD (UTC)
    BytesIn    map[string]int64  // per endpoint/worker
    BytesOut   map[string]int64
    Failures   map[string]int
    Requests   map[string]int
    CooldownTo map[string]time.Time
}

func (q *Quota) Observe(ev Event) Decision {
    q.resetIfNewDay()
    switch ev.Kind {
    case HTTP429, WSClose1015:                      // سقف/ rate limit سمت سرور
        q.cooldown(ev.Key, q.cfg.CooldownMinutes)
        return Rotate{To: q.NextSameFamily(ev.Key)}
    case ThroughputFloor:                            // افت پایدار سرعت
        q.cooldown(ev.Key, q.cfg.CooldownMinutes/2)
        return Degrade{Rotate: true}
    case TraceVerifyFail:
        q.cooldown(ev.Key, q.cfg.CooldownMinutes)
        return Rotate{Rescan: true}
    case Bytes:                                      // سقف دلخواه کاربر
        if q.cfg.DailyBytes > 0 && q.totalBytes() >= q.cfg.DailyBytes {
            return Stop{Reason: "daily_bytes_reached"}
        }
    case WorkerRequest:
        if q.Requests[ev.Key] >= q.workerSoftCap(ev.Key) {
            return Rotate{To: q.NextWorker()}
        }
    }
    return Nothing{}
}
```

- WARP رایگان «سقف روزانه بایت» رسمی ندارد؛ آنچه واقعاً دیده می‌شود rate-limit و افت سرعت است. پس ماژول بر **سیگنال** کار می‌کند، نه بر عدد خیالی.
- Worker سقف واقعی دارد (۱۰۰k/day رایگان) → سقف نرم ۹۰k در کانفیگ و چرخش بین نمونه‌ها.
- شمارنده‌ها در `quota.json` (روزانه ریست UTC) و در لاگ به‌صورت خلاصه.

## ۱۰. لاگ محلی

```go
// internal/logx/log.go
type Event struct {
    TS      time.Time `json:"ts"`
    Level   string    `json:"lvl"`
    Event   string    `json:"ev"`      // route.connected / stage.failed / quota.rotate …
    Route   string    `json:"route,omitempty"`   // wireguard|masque_h3|masque_h2|warpinwarp|worker
    Country string    `json:"country,omitempty"`
    Endpoint string   `json:"endpoint,omitempty"`
    Colo    string    `json:"colo,omitempty"`
    Loc     string    `json:"loc,omitempty"`
    Ms      int64     `json:"ms,omitempty"`      // زمان handshake
    Attempt int       `json:"attempt,omitempty"`
    Err     string    `json:"err,omitempty"`
}
```

- نمونه: `{"ts":"2026-12-13T09:12:03.221Z","lvl":"info","ev":"route.connected","route":"masque_h2","country":"DE","endpoint":"162.159.198.7:443","colo":"FRA","loc":"DE","ms":412,"attempt":2}`
- rotate در ۱ مگابایت × ۵ فایل؛ هرگز به شبکه ارسال نمی‌شود.
- `redact: true` → کلید خصوصی، توکن Bearer، UUID/پسورد Worker، و (اختیاری) IP خروج در لاگ `****` می‌شوند.
- UI فقط ۲۰۰ خط آخر را از `logx.Tail(200)` می‌گیرد (بدون خواندن فایل هر بار).

</div>
