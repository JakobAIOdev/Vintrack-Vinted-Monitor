# Troubleshooting

Start with service state and recent, scoped logs:

```bash
docker compose ps
docker compose logs --since=10m control-center-migrate control-center worker vinted-service
```

Redact session tokens, OAuth secrets, webhook URLs, bot tokens, proxy
credentials, and personal data before sharing any output.

## Compose configuration does not render

Validate without printing resolved secrets:

```bash
docker compose config --quiet
make config-check    # needs Node.js on the host
```

`make config-check` names the setting that is wrong: template secrets, a
missing login provider, a `VINTRACK_SITE_ADDRESS` that does not match
`AUTH_URL`, incomplete credential pairs, or a missing Telegram webhook secret.

If it fails:

1. confirm `.env` exists;
2. compare variable names with `.env.example`;
3. look for unquoted values containing shell-sensitive characters;
4. run `make init` to fill missing or template secrets. It does not replace an
   existing `.env` or change secrets that are already set.

## Port 80 or 443 is already in use

```text
Error response from daemon: ports are not available: ... listen tcp 0.0.0.0:80: bind: address already in use
```

Caddy publishes ports 80 and 443, and another web server on the host already
holds one of them. The other services have started; only Caddy and the services
Compose had not reached yet are missing.

- On your own computer, Caddy is not needed. Start without it and open
  `http://localhost:3000`:

  ```bash
  make local
  ```

- On a server that should serve HTTPS itself, stop the other web server, then
  run `make up` again.
- On a server with an existing reverse proxy, keep that proxy, start with
  `make local`, and forward it to `127.0.0.1:3000`.

Find the process that holds the port with `sudo lsof -nP -iTCP:80 -sTCP:LISTEN`.

## A required secret is missing

Vintrack needs both:

```env
AUTH_SECRET=...
VINTED_SESSION_ENCRYPTION_KEY=...
```

`make init` generates whichever of the two is missing or still has its template
value. To generate one by hand:

```bash
openssl rand -base64 32
```

Do not rotate `VINTED_SESSION_ENCRYPTION_KEY` on an established database merely
to fix startup. Existing linked sessions were encrypted with the original key.
Restore the original value from the deployment's secret backup.

## Migration container fails

Inspect only the migration logs:

```bash
docker compose logs control-center-migrate
```

Confirm PostgreSQL is healthy:

```bash
docker compose ps postgres
```

The supported production path is `prisma migrate deploy`. Do not use
`prisma db push --accept-data-loss` and do not delete the Postgres volume as a
generic fix.

After resolving connectivity or configuration:

```bash
docker compose up --force-recreate control-center-migrate
```

## Login callback error

Confirm all three locations use the same scheme and hostname:

- `AUTH_URL`;
- the Caddy `VINTRACK_SITE_ADDRESS`;
- the OAuth/OIDC callback registered with the identity provider.

Discord callback:

```text
https://vintrack.example.com/api/auth/callback/discord
```

OIDC callback:

```text
https://vintrack.example.com/api/auth/callback/oidc
```

GitHub callback:

```text
https://vintrack.example.com/api/auth/callback/github
```

The default local configuration uses port 3000 for `AUTH_URL`; Caddy listens
on port 80 instead. Match your callback to the URL you actually use. `make dev`
does not run Caddy or require OAuth credentials.

When OIDC is partially configured, remove the incomplete values or set issuer,
client ID, and client secret together.

If GitHub reports `OAuthAccountNotLinked`, do not enable automatic email
linking. Sign in with the member's existing Discord/OIDC provider and connect
GitHub from **Account**. For star, Sponsors, webhook, or sync failures, see the
[GitHub rewards troubleshooting section](github-rewards.md#troubleshooting).

## Caddy does not obtain a certificate

Check:

- public DNS resolves to the host;
- ports 80 and 443 reach Caddy;
- no other service occupies those ports;
- `VINTRACK_SITE_ADDRESS` is a hostname, not an HTTPS URL with a path;
- Caddy logs show the exact ACME error.

```bash
docker compose logs --since=10m caddy
```

A local instance does not need Caddy or a certificate: start it with
`make local` and open `http://localhost:3000`.

## My first account has no Admin menu

Production signups start with the `free` role, including the first user. Sign
in once, run `make admin` (see the
[first-admin setup](getting-started.md#5-grant-your-first-account-admin-access)),
then reload the dashboard. The automatic admin
from `make dev` belongs to a separate development database.

## The extension works on the demo but not my own domain

The public downloads authorize only `https://vintrack.jakobaio.dev`. Follow the
[self-hosted extension guide](browser-extension.md#self-hosted-domain) to update
both manifest permissions and the two JavaScript origin allowlists. Changing
`AUTH_URL` or `BROWSER_EXTENSION_FIREFOX_URL` alone is insufficient.

For localhost, Chrome needs `dist/chrome-development`; Firefox needs the
separate development copy described in that guide. Use port 3000 and reload
already-open pages after loading the extension. Temporary Firefox add-ons
must be loaded again after a browser restart.

## Worker reports no usable proxies

Check the monitor's Vinted region and selected proxy source. For a static file:

```bash
test -f apps/worker/proxies.txt
```

Accepted formats include HTTP(S), SOCKS4/5, `host:port:user:pass`, and
`host:port`. UK catalog monitoring requires IPv4 proxies.

The shared free pool is intentionally health-gated and can be unavailable for a
region. Use a personal proxy group for dedicated capacity. Do not reduce
validation thresholds blindly; inspect regional health and worker logs first.

## Old catalog items appear after a worker restart

The worker stores each search's original muted baseline in PostgreSQL, so
restarting it or losing Redis's seen-item cache does not alert that baseline
again. Each comma-separated search keeps its own fixed boundary; newer items
can still be caught up after a pause or restart.

When upgrading from a version without durable baselines, each existing search
establishes a muted baseline on its first nonempty successful scan. That scan
does not send alerts, including for items published during the preceding
downtime. Later restarts reuse the saved boundary. A new search or changed
catalog filters establish a new baseline.

Apply database migrations before starting the updated worker. If its logs
report `load catalog baselines` or `persist catalog baseline`, resolve the
database error; the worker waits for durable storage before processing that
search.

## Catalog requests return 401

A regional Vinted catalog session may need an initial homepage request to
establish cookies before the JSON catalog endpoint succeeds. The worker owns
this session lifecycle.

Check:

- the monitor's region matches the catalog host;
- the proxy stays stable for the client session;
- the configured TLS profile is supported;
- system time is correct;
- recent upstream responses are not a challenge or access-denial page.

Do not copy browser cookies or bearer tokens into source or issue reports. Do
not add CAPTCHA or authentication bypass logic.

## Telegram connects but alerts do not arrive

Verify:

- bot token and public username are correct;
- `AUTH_URL` is public HTTPS;
- the webhook targets `/api/telegram/webhook`;
- `TELEGRAM_WEBHOOK_SECRET` is set (the webhook answers 503 while it is empty)
  and matches the registered secret; `make telegram-webhook` registers it again;
- Telegram notifications are enabled for the monitor;
- worker logs show no redacted delivery error.

After changing Telegram variables, recreate affected services:

```bash
docker compose up -d --force-recreate control-center worker
```

## App push is not set up or does not arrive

**App push says "not set up on this Vintrack instance".** The VAPID keys are
missing, which is the case for instances installed before app push existed.
Generate them and restart both services:

```bash
make init
docker compose up -d --force-recreate control-center worker
```

`make init` only adds missing values; existing secrets stay unchanged.

**The test does not arrive.** Check:

- the dashboard is opened over HTTPS;
- on iPhone or iPad, push was turned on inside the app on the Home Screen, not
  in a Safari tab;
- notifications for Vintrack are allowed in the system settings;
- `make config-check` reports no VAPID error;
- worker logs show `[push] web push enabled` at startup and no
  `push service rejected the message` errors. `BadJwtToken` or HTTP 403 means
  the worker's `VAPID_PRIVATE_KEY` does not match the public key the device
  subscribed with: restore the original pair, or turn push off and on again on
  each device.

## Live feed is stale

Confirm the control center and Redis are healthy:

```bash
docker compose ps control-center redis
docker compose logs --since=10m control-center redis
```

Then verify the worker is storing new detections. A working dashboard with no
new events can simply mean no listing matched the active filters.

## Requesting help

If the problem remains:

1. record the Vintrack release or commit;
2. note the deployment method and affected component;
3. capture a short, redacted log excerpt;
4. describe reproducible steps;
5. open a GitHub bug report or ask in the
   [Vintrack Discord](https://discord.gg/WbEpEjaWjP).

Security vulnerabilities belong in
the [repository security policy](https://github.com/JakobAIOdev/Vintrack-Vinted-Monitor/security/policy),
not a public issue.
