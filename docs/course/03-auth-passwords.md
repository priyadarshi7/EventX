Title: Auth I: users and passwords
Part: Identity
Time: 2 hours
Summary: The users schema, argon2id password hashing, register and login that do not leak who has an account.

## Goal

An `auth` service with `POST /auth/register` and `POST /auth/login`, storing passwords safely, in its own database.

## The idea

### Never store passwords, store hashes made to be slow

A hash function like SHA-256 is fast, which is exactly what an attacker wants when guessing billions of passwords per second. A **password hash** is deliberately expensive in time *and memory*. We use **argon2id**, the current recommendation, with a random per-password **salt** so identical passwords produce different hashes.

```go
func Hash(plain string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil { return "", err }
	key := argon2.IDKey([]byte(plain), salt, 3 /*time*/, 64*1024 /*KiB*/, 2 /*threads*/, 32)
	// store parameters with the hash so you can raise them later
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=3,p=2$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}
```

Verification parses the stored string, recomputes with the same parameters, and compares with `subtle.ConstantTimeCompare` (a normal `==` returns early and leaks timing).

!!! note "Why store the parameters in the hash string"
    In two years you will want stronger settings. With parameters inside each hash you can verify old hashes and **re-hash on next login** with the new ones, no flag day needed.

### The schema

```sql
CREATE EXTENSION IF NOT EXISTS citext;

CREATE TABLE users (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email         CITEXT NOT NULL UNIQUE,      -- case-insensitive unique
    name          TEXT NOT NULL,
    password_hash TEXT,                        -- NULL for social-only accounts (chapter 4)
    role          TEXT NOT NULL DEFAULT 'user',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT users_role_valid CHECK (role IN ('user','partner','admin'))
);
```

`CITEXT` makes `Alice@x.com` and `alice@x.com` the same email, enforced by the unique index. An `updated_at` trigger is a nice extra; write one and see how the database can do bookkeeping for you.

## Build it

### Register

1. Decode JSON. **Reject unknown fields** (`dec.DisallowUnknownFields()`) and cap the body size (`http.MaxBytesReader`, 1 MiB).
2. Validate: email shape, name length, **password length 10 to 72 characters** (long enough to resist guessing, short enough to bound hashing cost).
3. Hash, then `INSERT`. On unique violation (`pgconn.PgError` code `23505`) return `409 email_taken`.
4. Return a **response DTO** (id, email, name, role), never the database row. If you return the row struct, the day someone adds a column it leaks.

!!! note "Why Register is race-safe"
    Two simultaneous registrations of the same email: do not check "does it exist?" first and then insert. That has a gap. Just `INSERT` and let the unique index decide. Exactly one wins, the other gets `23505`. The database is the arbiter.

### Login that does not reveal who has an account

A naive login returns "no such user" for unknown emails and "wrong password" for wrong ones. That lets an attacker enumerate your users. Return the **same** message and, importantly, take the **same time**:

```go
user, err := q.GetUserByEmail(ctx, email)
hash := dummyHash                       // a precomputed argon2 hash of a random string
if err == nil && user.PasswordHash != nil { hash = *user.PasswordHash }
ok := password.Verify(req.Password, hash)   // always runs argon2, found or not
if err != nil || !ok {
    writeError(w, 401, "invalid_credentials", "email or password is incorrect")
    return
}
```

Without the dummy verify, unknown emails answer in 1 ms and real ones in 80 ms. An attacker measures the difference and learns who is registered.

!!! try "Try it"
    Time 20 logins for a real email and 20 for a fake one, first without the dummy verify, then with it. Plot the two. This is a real attack; seeing it makes the fix stick.

## Prove it

Write these tests (service level, real Postgres):

- Register then login succeeds; wrong password is `401`.
- Registering `A@x.com` then `a@X.com` gives `409`.
- 50 goroutines registering the same email: exactly one `201`, forty-nine `409`.
- The response body never contains `password_hash`.
- Unknown email and wrong password produce identical bodies.

## Pitfalls

!!! warning "Do not trim or truncate passwords silently"
    Hash exactly what the user typed (after enforcing length). Silent truncation means two different passwords can log in as the same account.

!!! warning "Argon2 cost is a DoS lever"
    Each login costs ~64 MiB for ~80 ms. An attacker hammering `/login` burns your CPU and memory. That is why the next chapter adds rate limits *before* hashing.

## Exercises

1. Write `NeedsRehash(hash)` that returns true when stored parameters are weaker than current ones, and re-hash on successful login.
2. Add `GET /auth/me` once you have tokens (next chapter). What should it return for a deleted user?
3. Why is SHA-256 acceptable for *refresh tokens* (next chapter) but not for passwords? (Think about how much entropy each secret has.)
