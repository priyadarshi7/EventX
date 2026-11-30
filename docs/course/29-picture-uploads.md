Title: Picture uploads: files that never touch your server
Part: Features
Time: 4 hours
Summary: Posters, banners and photos uploaded straight to S3 storage with short-lived links, cleaned and checked by catalog, kept private until approved, and limited per partner.

## Goal

A partner adds several pictures to an event. An admin approves them. Only then can the public see them. Before this, an event held only a **link** to a picture on someone else's site, which can break, be huge, or be swapped after approval.

## Run it

Apply catalog migrations `000008` and `000009`. Then, without any account, use a stand-in storage on your machine:

```bash
python scripts/fake_s3.py        # terminal 1
```

```powershell
# terminal 2: catalog, pointed at the stand-in
$env:S3_ENDPOINT='http://127.0.0.1:9400/s3'; $env:S3_REGION='local'
$env:S3_ACCESS_KEY_ID='local'; $env:S3_SECRET_ACCESS_KEY='local'
$env:S3_PUBLIC_URL='http://127.0.0.1:9400/s3/event-images'
python scripts/run_service.py catalog
```

Sign in as a partner, open an event in the partner console and add pictures.

The stand-in checks no signatures and forgets everything when it stops. It proves the flow, not your storage settings.

### With Supabase Storage

1. Create a Supabase project.
2. In **Storage**, create a bucket `event-uploads` with **public off**. Set its file size limit to 3 MB and allowed type to `image/jpeg`. It receives uploads and holds pictures that are not approved.
3. Create a bucket `event-images` with **public on**. It holds approved pictures.
4. In the Storage S3 settings, turn the S3 connection on, note the endpoint and region, and create an access key.
5. Add to the root `.env`:

```bash
S3_ENDPOINT=https://<project-ref>.storage.supabase.co/storage/v1/s3
S3_REGION=<region shown on that page>
S3_ACCESS_KEY_ID=<key id>
S3_SECRET_ACCESS_KEY=<secret>
S3_PUBLIC_URL=https://<project-ref>.supabase.co/storage/v1/object/public/event-images
```

6. Check it, then restart catalog:

```bash
python scripts/run_service.py storagecheck
```

It tries seven things against your real buckets, including the ones that are easy to set wrong: that uploads are private, that signed links work, and that a file over the limit is refused.

!!! warning "These keys open every bucket"
    S3 access keys ignore Supabase's row-level rules. Only catalog gets them (`run_service.py` withholds them from the other services). They never go in the web app.

## The flow

```
browser                     catalog                        storage
  | shrink, re-save as JPEG     |                              |
  |-- POST images {kind} ------>| check allowance, take a slot |
  |<------- upload links -------| sign 2 links                 |
  |------------------- PUT picture, PUT thumbnail ------------>| PRIVATE: events/…
  |-- POST .../complete ------->|--- read both --------------->|
  |                             | remove camera data, check    |
  |                             |--- write the clean bytes --->| PRIVATE: checked/events/…
  |<--------- in review --------|                              |

admin approves                  |--- copy to ----------------->| PUBLIC
```

An admin's own upload needs no review, so `complete` publishes it directly.

## The ideas

### 1. Keep files off your server

A **presigned URL** is an address with a signature in it: "whoever holds this may `PUT` this one file for ten minutes". The browser uploads straight to storage, so a small server never spends its bandwidth receiving files. The secret key stays in catalog.

Signing is only arithmetic. Catalog does not call storage to create a link.

### 2. An upload link can be used twice

Until it expires, the same link can overwrite the same file. If anyone relied on that file, someone could upload a harmless picture, have it approved, then replace it.

So catalog reads the bytes, checks them, and writes **those same bytes** under a new name that no upload link was ever made for. Copying "whatever is at the upload name now" after checking would leave a gap between the check and the copy.

### 3. Private until approved

A picture's address is hard to guess, but "hard to guess" is not "private": links get copied and logged. An unapproved or rejected picture therefore stays in the private bucket. The owner and the admin see it through a **signed link** that expires after 15 minutes, made fresh each time they list pictures.

Approving copies the files to the public bucket and *then* records the address. If storage fails in between, the picture is still pending and the admin can try again.

The database enforces the rule, so a future bug cannot quietly break it:

```sql
CHECK (CASE WHEN state = 'ready' AND review = 'approved'
            THEN url IS NOT NULL ELSE url IS NULL END)   -- thumb_url too
```

### 4. A fresh name for every copy

Two admins click Approve together, or a slow "complete" is sent twice. If both wrote to the same name, the loser's cleanup would delete the winner's file. Instead every attempt writes under a new random name, one conditional `UPDATE` decides the winner, and each loser deletes only what it wrote. The test sends ten approvals at once and finds exactly one public copy.

### 5. Believe nothing, keep only what you need

The browser's "complete" carries no sizes and no type. Catalog reads the file, refuses to read more than the limit, and decodes the JPEG header itself. A refused picture is deleted and its place freed.

A camera writes the location, device and time into a photo. The web app drops these when it re-saves the picture, but a hand-written client need not. So the server removes them too (`internal/media/jpeg.go`). A JPEG is a list of labelled segments, and catalog keeps an **allow list**: the ones needed to draw the picture. Everything else goes, including kinds nobody thought of, which a block list would miss.

It copies the compressed picture data without decoding it. That costs very little processing, which matters on a small free server. The trade-off: it does not prove the picture data is sound.

### 6. Let the database enforce limits

"At most 8 gallery photos" cannot be checked with count-then-insert: two uploads count 7 and both insert. Each picture takes a numbered **slot**, unique per event and kind. Racing uploads collide on the constraint, and the loser tries the next slot.

The storage allowance (100 MB per partner, `PARTNER_STORAGE_MB`) is a **sum**, which no unique constraint can express. So `ReserveWithinQuota` takes a lock on the partner for the length of a transaction:

```sql
SELECT pg_advisory_xact_lock(hashtextextended('partner-storage:' || $1, 0));
```

Then it adds up what the partner stores, counting each upload still in flight as the largest it may be (3.5 MB), and inserts only if that fits. Counting the worst case up front means nothing has to be refused after the upload. Remove the lock and the test lets about twice as many through.

An upload link does not limit a file's size. The bucket's own limit does, which is why `storagecheck` tests it.

### 7. Approve what was seen

Approving an event sends the ids of the pictures **on the admin's screen**. One uploaded a moment before the click is not approved unseen; it appears under **Picture reviews**, where pictures added to live events also go.

### 8. A copy where reads happen

Every card and ticket already shows `events.poster_url`. It is now a copy of the newest approved poster, updated when approved posters change, so no list needs a join. The price of a copy: every place that changes the original must update it.

### 9. Say when something changed

The website saves catalog's answers and reuses them, which keeps pages fast and spares the database. The cost is delay: an approved poster could stay unseen for minutes, and on a rarely visited page the old one could be shown once much later.

Rather than shortening every lifetime, catalog **announces** the change. Each saved answer carries a label:

```ts
"use cache";
cacheTag(eventTag(id));   // "event:<id>"
```

After an approval, a removal of a public picture, or a deleted event, catalog calls `POST /hooks/catalog-changed` with a shared secret, and the website drops everything labelled with that event, and the city listings: `revalidateTag(tag, { expire: 0 })`.

Three details matter:

- **The message is a hint.** The database is already correct. It is sent in the background, and if it is lost the old timed refresh still happens.
- **Every layer must forget.** Catalog first clears its own Redis copy of the city listings. Otherwise the website would refresh, read the old list again, and keep that.
- **The hook is protected.** Anyone who could call it could make the site fetch everything again and again. The secret is compared in constant time, there is no default outside development, and catalog never follows a redirect with it.

For local development both sides already know a development secret. In production set `WEB_REFRESH_URL` and `WEB_REFRESH_SECRET` for catalog, and the same `WEB_REFRESH_SECRET` for the website.

### 10. Cleaning up

- Deleting removes the **row first** (nobody sees it any more), then the files. The worst case is an unused file, never a broken picture.
- Abandoned uploads are swept the next time that partner uploads. No background job, so nothing keeps a sleeping database awake.

## API

| Call | Who | Does |
|---|---|---|
| `GET /events/{id}/images` | anyone | approved pictures of a public event |
| `GET /events/{id}/images/mine` | owner, admin | all of them; unapproved ones with signed links |
| `POST /events/{id}/images` `{kind}` | owner, admin | allowance check, slot, upload links |
| `POST /events/{id}/images/{image}/complete` | owner, admin | clean, check and keep (safe to repeat) |
| `DELETE /events/{id}/images/{image}` | owner, admin | remove |
| `GET /admin/reviews/images` | admin | new pictures on live events |
| `POST /admin/reviews/images/{image}` | admin | approve (publish) or reject |

Refusals worth knowing: `409 too_many_images`, `409 storage_limit`, `409 not_uploaded`, `422 invalid_image`, `502 storage_unavailable`, `503 uploads_not_configured`.

## Tests

- `services/catalog/internal/httpapi/images_integration_test.go`: review rules, privacy, ownership, bad files, the swap attempt, both limits under concurrency, racing approvals, storage failure, cleanup.
- `services/catalog/internal/media/jpeg_test.go`: what is removed, that no pixel changes, and a fuzz test (`go test ./internal/media -fuzz FuzzCleanJPEG`).
- `services/catalog/internal/media/s3_test.go`: what the client sends (no checksum headers, which Supabase does not implement).
- `web/src/components/pictures.test.tsx`: preparing, uploading, failure, review screens.
- `services/catalog/internal/webrefresh/webrefresh_test.go` and `web/src/lib/catalog-changed.test.ts`: the message and the hook that receives it.

## Limits

- A visitor who already has a page open may keep seeing the old version for about 30 seconds (the browser's own copy). If a refresh message is lost, the change waits for the timed refresh.
- Only changes to events and their pictures are announced. A new show still appears in listings after about two minutes.
- The server checks the JPEG header and structure, not every byte of picture data.
- A deleted public picture can linger in browser or network caches for up to a day: that is how long published files may be kept.
- When many pictures are approved with their event and storage is slow, some may remain pending. They appear under Picture reviews.
- No reordering or cropping.
- A file can be left in storage if a delete fails, if the server stops halfway through publishing, or if an upload link is used again after its picture was completed or deleted.
- The allowance is the same for every partner and the console does not show how much is used. An admin's uploads to a partner's event count towards that partner.

## Try it

!!! try "Swap a picture"
    Change `approve` to publish from the upload name instead of the checked copy. Which test catches it?

!!! try "Break the allowance"
    Remove the lock line in `internal/db/quota.go` and run `TestImages_PartnerStorageAllowance`. How many uploads get through?

!!! try "Share the names"
    Make `newFileKey` return the picture's `storage_key` alone and run the approval race. Explain what happens to the public file.

!!! try "Send camera data"
    With the link from the API, upload a photo straight from your phone using `curl`. Compare it with what is published.

## Check yourself

1. Why must the checked copy have a different name from the upload?
2. A picture's address is random. Why is that not enough to keep it private?
3. Why is the public copy written before the database says "approved", and what can be left behind if the server stops between the two?
4. Why does a unique constraint hold the slot limit but not the storage allowance?
5. Why an allow list of JPEG segments rather than removing only EXIF?
