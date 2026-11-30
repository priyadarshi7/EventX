Title: Auth II: tokens, sessions, Redis, Google login
Part: Identity
Time: 3 hours
Summary: Short-lived signed access tokens, rotating refresh tokens with theft detection, Redis rate limits, and OAuth2 with Google.

## Goal

Logged-in sessions that other services can verify without calling auth, that survive a page refresh, that detect stolen refresh tokens, and that cannot be brute-forced.

## The idea

### Two tokens, two jobs

| | Access token | Refresh token |
|---|---|---|
| Format | signed JWT | 32 random bytes, opaque |
| Lifetime | **15 minutes** | days |
| Sent to | every API call (`Authorization: Bearer`) | only `POST /auth/refresh` |
| Stored by browser in | **JavaScript memory only** | **HttpOnly cookie** |
| Verified by | any service, locally | auth service, against the database |

A short access token limits damage if it leaks (it expires soon) and lets services verify it **without a network call**. The refresh token lets the user stay signed in for days, but is invisible to JavaScript, so an XSS bug cannot steal it.

### Why EdDSA (Ed25519) and a public key

Auth **signs** tokens with a private key. Booking, catalog and payment **verify** with the matching public key, so none of them can forge a token, even if they are fully compromised. (With a shared HMAC secret every verifying service could mint admin tokens.)

```go
// auth: sign
claims := jwt.MapClaims{
    "sub":  user.ID.String(),
    "role": user.Role,
    "jti":  uuid.NewString(),           // unique id, used by the logout denylist
    "iat":  now.Unix(),
    "exp":  now.Add(15 * time.Minute).Unix(),
}
signed, _ := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(privateKey)
```

```go
// booking/catalog/payment: verify (public key only)
tok, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) { return publicKey, nil },
    jwt.WithValidMethods([]string{"EdDSA"}),   // refuse "none" and algorithm-confusion tricks
    jwt.WithExpirationRequired())
```

!!! warning "Always pin the algorithm"
    `WithValidMethods` is not decoration. The classic JWT attacks (`alg: none`, or swapping RS256 for HS256 using the public key as the HMAC secret) work against code that trusts the token's own header.

!!! note "When does a role change reach an existing token?"
    Only when it is next refreshed (up to 15 minutes). The role is baked into the signed token. That is the price of not calling auth on every request. For anything dangerous (admin-only actions), the backend still checks, and a revoked partner's refresh tokens are deleted so the change lands within 15 minutes.

### Refresh token rotation and reuse detection

The refresh token is a random string. We store only its **SHA-256 hash** (a database leak must not hand out sessions). On every use the token is **rotated**: the old one is marked used, a new one issued, both in the same **family**.

```sql
CREATE TABLE refresh_tokens (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    family_id   UUID NOT NULL,           -- all tokens descended from one login
    token_hash  BYTEA NOT NULL UNIQUE,   -- sha256(token)
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ,
    replaced_by UUID REFERENCES refresh_tokens(id)
);
```

The theft rule: if a token that was **already rotated** is presented again, someone has a copy. Nobody legitimate would reuse it. **Revoke the whole family** (log out every descendant). The thief and the real user are both forced to log in again, and the attacker's stolen token is dead.

```go
// inside one transaction, row locked FOR UPDATE:
switch {
case tok.RevokedAt != nil && tok.ReplacedBy != nil:
    revokeFamily(ctx, tx, tok.FamilyID)    // reuse detected
    return ErrReused
case expired(tok):
    return ErrInvalid
default:
    next := issue(ctx, tx, tok.UserID, tok.FamilyID)
    markReplaced(ctx, tx, tok.ID, next.ID)
}
```

!!! note "Why SHA-256 is fine here but not for passwords"
    A refresh token is 256 bits of randomness; nobody can guess it, so a fast hash is enough to protect it at rest. A password has maybe 30 bits of entropy, so the hash must be slow to make guessing expensive.

### The cookie

```go
http.SetCookie(w, &http.Cookie{
    Name: "refresh", Value: raw, Path: cookiePath,
    HttpOnly: true, Secure: secureCookies, SameSite: http.SameSiteStrictMode,
    MaxAge: 14 * 24 * 3600,
})
```

`COOKIE_SECURE=false` only for plain-http local dev. `COOKIE_PATH` must match where the browser sees the auth routes (`/api/auth` behind the Next proxy), or the cookie is never sent.

### Redis: rate limits and the logout denylist

Redis is **not** the source of truth for anything here, and both uses **fail open**: if Redis is down, login still works (but a log line screams). Availability of login matters more than perfect throttling for a few minutes.

Rate limiting with a fixed window, atomically:

```lua
-- KEYS[1] = "rl:login:ip:1.2.3.4"  ARGV[1] = window seconds
local n = redis.call("INCR", KEYS[1])
if n == 1 then redis.call("EXPIRE", KEYS[1], ARGV[1]) end
return n
```

Use two keys: **per IP** (stops one machine spraying many accounts) and **per account** (stops many machines hammering one account). Run the check **before** the expensive argon2 verify.

Logout: access tokens cannot be un-issued, so on logout store the token's `jti` in Redis with a TTL equal to its remaining life. `RequireAuth` checks the denylist. (Other services skip this check: they accept up to 15 minutes of staleness, a documented trade-off.)

### Google sign-in (OAuth2 + OpenID Connect)

The flow, and the three defences that matter:

1. Browser → `GET /auth/google/login`. We create a random **state**, store it in a short-lived cookie, and redirect to Google.
2. Google → `GET /auth/google/callback?code=...&state=...`. We verify **state matches the cookie** (stops login CSRF), exchange the code for an ID token, verify the ID token's signature, audience and expiry.
3. We find or create the user by the stable Google **subject** (not email!) in an `identities(provider, subject)` table, set the refresh cookie, and redirect to the frontend, which then calls `/auth/refresh` to get an access token. **Tokens never travel in a URL.**

Defences: `state` (CSRF), **PKCE** (code interception), and the account-linking rule below.

!!! warning "Never link accounts by email alone"
    If a Google email matches an existing *password* account, auto-linking lets an attacker who controls that Google address take over the account (or the reverse: pre-register someone's email with a password you know). Until email verification exists, we return `409 account_exists`. Google-created accounts are fine.

!!! warning "SameSite for the state cookie"
    The state cookie must be `SameSite=Lax`. `Strict` cookies are not sent on the cross-site redirect back from Google, and every login fails with `invalid_state`.

!!! warning "Path for the state cookie"
    Its path must cover the callback **as the browser sees it**: `/auth/google` when Google returns straight to auth, `/api/auth/google` when it returns through the web app. We derive it from `GOOGLE_REDIRECT_URL`.

### The web side

| Piece | Job |
|---|---|
| "Continue with Google" | a plain link to `/api/auth/google/login`: the browser must leave the app |
| remembered address | the page to return to is kept in `sessionStorage` and checked again when read |
| `/auth/callback` | waits while the new cookie becomes an access token, then goes back |
| `/login?error=...` | shows our own sentence for each known reason, never the text from the address |

To switch it on, create an OAuth client (type *Web application*) in the Google Cloud console, add the redirect address `http://localhost:8081/auth/google/callback`, and set `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL` and `FRONTEND_URL=http://localhost:3000` in `.env`. While the consent screen is in *Testing*, only the test users you list can sign in. Open the app as `localhost`, not `127.0.0.1`: cookies belong to the host name.

## Build it

1. `internal/password`: Hash, Verify, constant-time compare.
2. `internal/token`: `Sign(user)`, `Verify(raw)`; and the refresh generator `New() (raw, hash)`.
3. `internal/service`: `Register`, `Login`, `Refresh` (transaction, `FOR UPDATE`), `Logout`.
4. `internal/httpapi`: handlers, `RequireAuth` middleware (parse bearer, verify, check denylist, put claims in context), `/auth/me`.
5. Redis limiter and denylist as small packages with interfaces so tests can use fakes.
6. Google: only mount the routes when `GOOGLE_CLIENT_ID` is set.

## Prove it

- Access token expires; tampering with one byte fails verification; `alg: none` is refused.
- Using the same refresh token twice revokes the whole family (the *new* token stops working too).
- **Two refreshes in parallel** with the same token: exactly one succeeds or both fail safely, never two live children.
- 11th login attempt in the window returns `429` with `Retry-After`.
- Logged-out access token is rejected by `/auth/me`.
- With Redis stopped, login still works (fail open).

## Pitfalls

!!! warning "The double-submit race"
    Two browser tabs refresh at the same moment with the same token. Server-side the second looks like **reuse**, so the family is revoked and the user is logged out for no reason. We fix it on the client: refresh is single-flight inside a tab, and serialised across tabs with the Web Locks API (chapter 10).

!!! warning "Behind a proxy, the TCP peer is not the user"
    We keyed per-IP limits on `RemoteAddr`. Behind the gateway every request came from the gateway's address, so every user shared one bucket. Chapter 13 fixes this with a trusted-proxy rule.

## Exercises

1. Add `GET /.well-known/jwks.json`-style key exposure and design key rotation (two valid public keys during a switchover). What field in the token tells verifiers which key signed it?
2. Make `/auth/logout-all` revoke every session of a user.
3. Write the test that proves reuse detection by mutation: comment out the family revoke and watch the test fail.
