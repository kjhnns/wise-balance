# wise-balance

A tiny Go web app that shows your Wise account balances behind a password, plus
an iOS Home Screen widget (Scriptable). It proxies the Wise API: there is no
database, just a 60-second in-memory cache so refreshing and widget polling do
not hammer Wise.

Built with the Go standard library only (`net/http`, `html/template`,
`crypto/sha256`, `crypto/hmac`, `crypto/subtle`). No web framework, no external
dependencies.

## What it does

- `GET /` mobile-friendly HTML page listing all currency balances, session-gated
  by a login form.
- `GET /api/balance` JSON for the widget, e.g.
  `{"balances":[{"currency":"CHF","amount":987.65},{"currency":"EUR","amount":1234.56}],"fetched_at":"2026-06-27T10:00:00Z"}`,
  protected by a bearer token.
- `GET /healthz` unauthenticated 200, for uptime checks.

## Auth model

One hashed secret. The app stores only `APP_PASSWORD_HASH`, the lowercase hex
sha256 of your chosen app password. The plaintext password never lives anywhere
in the app or the widget.

- The HTML page uses a login form. The plaintext is submitted over TLS, hashed
  server-side, and compared in constant time. On success an HMAC-signed session
  cookie is set (signed with `SESSION_SECRET`).
- `/api/balance` accepts `Authorization: Bearer <sha256-hex-of-app-password>`,
  compared in constant time. The widget sends this hash, so the raw password is
  not in the widget config either.

The app refuses to start if `APP_PASSWORD_HASH` or `SESSION_SECRET` is unset.

## Configuration (env vars)

| Var                 | Default                          | Notes |
|---------------------|----------------------------------|-------|
| `PORT`              | `8080`                           | listen port |
| `APP_PASSWORD_HASH` | (required)                       | lowercase hex sha256 of the app password |
| `SESSION_SECRET`    | (required)                       | random secret to sign session cookies |
| `WISE_API_TOKEN`    | (required for real data)         | Wise personal API token |
| `WISE_PROFILE_ID`   | auto-discovered                  | pin a profile id to skip discovery |
| `WISE_API_BASE`     | `https://api.transferwise.com`   | override for tests / local stub |
| `BASE_URL`          | (optional)                       | public URL, for reference |

Generate the password hash:

```
printf '%s' 'your-app-password' | shasum -a 256
```

Generate the session secret:

```
openssl rand -hex 32
```

## Run locally

```
export APP_PASSWORD_HASH=$(printf '%s' 'your-app-password' | shasum -a 256 | cut -d' ' -f1)
export SESSION_SECRET=$(openssl rand -hex 32)
export WISE_API_TOKEN=your-wise-token
go run ./...
```

Then open http://localhost:8080 and sign in.

For local smoke testing without a real Wise token, point `WISE_API_BASE` at a
stub HTTP server (see the tests in `handlers_test.go` for the stub shape).

## Getting a Wise API token

1. Log in to Wise in a browser.
2. Settings -> API tokens (or https://wise.com/settings/ -> "API tokens").
3. Create a personal token with read access and copy it.

The Wise endpoints used are:

- `GET /v2/profiles` to discover the profile id (prefers the `personal`
  profile when several exist; override with `WISE_PROFILE_ID`).
- `GET /v4/profiles/{profileId}/balances?types=STANDARD` to list balances.

## Security note

The Wise API token has broad access to your Wise account. Keep it ONLY in the
environment (the systemd `EnvironmentFile`, or `passctl`). Never commit it to
this repo and never put it in the widget. The widget only ever holds the sha256
hash of the app password, which grants nothing beyond reading the balance page.

## iOS Home Screen widget (Scriptable, recommended)

The easy path is the free Scriptable app. No Xcode, no native app.

1. Install Scriptable from the App Store.
2. Open Scriptable, tap + to create a new script, and paste the contents of
   `widget/scriptable-widget.js`.
3. At the top of the script, set the two constants:
   - `BASE_URL` your deployment URL, e.g. `https://wise.example.com` (no trailing slash).
   - `TOKEN` the lowercase hex sha256 of your app password
     (`printf '%s' 'your-app-password' | shasum -a 256`). This is the bearer
     token, NOT the Wise token and NOT the plaintext password.
4. Run the script once inside Scriptable to confirm it loads the balance.
5. Long-press the Home Screen -> + -> Scriptable -> add a small widget.
6. Long-press the new widget -> Edit Widget -> Script: select this script.

The widget shows the primary currency large, other currencies small, and a
last-updated time. Change `PRIMARY_CURRENCY` near the top to pick which currency
is shown large.

Native WidgetKit alternative: you can build a SwiftUI WidgetKit extension that
hits the same `/api/balance` endpoint, but it needs Xcode and an app target.
Recommended: use Scriptable.

## Deploy (Hetzner VPS, behind Caddy)

Consistent with the gojoe.run shortener: a systemd unit serving on localhost,
with Caddy terminating TLS on a subdomain. See `deploy/`:

- `deploy/wise-balance.service` systemd unit (placeholder paths).
- `deploy/wise-balance.env.example` env file template (placeholders only).
- `deploy/Caddyfile.snippet` reverse-proxy block (host `wise.example.com`).

Outline:

```
go build -o /opt/wise-balance/wise-balance ./...
sudo cp deploy/wise-balance.service /etc/systemd/system/
sudo cp deploy/wise-balance.env.example /etc/wise-balance.env   # then edit, chmod 600
sudo systemctl daemon-reload
sudo systemctl enable --now wise-balance
# add the Caddyfile.snippet block to your Caddyfile, then: sudo systemctl reload caddy
```

## Tests

```
go test ./...
```

The tests stub the Wise API with `httptest`, so no real token is needed in CI.
They cover the auth gate (rejects without / with a wrong bearer), the
`/api/balance` happy path against the stub, the login/session flow, and
`/healthz`.
