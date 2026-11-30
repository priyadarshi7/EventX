-- Pictures of an event: posters, banners and a gallery. The files live in S3-compatible
-- storage; this table records which exist, whether they arrived, and whether an admin has
-- let the public see them.
CREATE TABLE event_images (
    id          UUID PRIMARY KEY,
    event_id    UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    -- 0 .. (limit for the kind - 1). Unique per event and kind, so two uploads racing for the
    -- last free place cannot both get it: the database enforces the limit.
    slot        INTEGER NOT NULL,
    storage_key TEXT NOT NULL UNIQUE,
    -- 'uploading': we signed an upload and have not yet seen the file. 'ready': checked.
    state       TEXT NOT NULL DEFAULT 'uploading',
    review      TEXT NOT NULL DEFAULT 'pending',
    review_note TEXT,
    url         TEXT,
    thumb_url   TEXT,
    width       INTEGER,
    height      INTEGER,
    bytes       BIGINT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    reviewed_at TIMESTAMPTZ,

    CONSTRAINT event_images_kind_valid   CHECK (kind IN ('poster', 'banner', 'gallery')),
    CONSTRAINT event_images_state_valid  CHECK (state IN ('uploading', 'ready')),
    CONSTRAINT event_images_review_valid CHECK (review IN ('pending', 'approved', 'rejected')),
    CONSTRAINT event_images_slot_unique  UNIQUE (event_id, kind, slot),
    -- A ready picture can always be shown.
    CONSTRAINT event_images_ready_has_urls CHECK (state <> 'ready' OR (url IS NOT NULL AND thumb_url IS NOT NULL))
);

CREATE INDEX event_images_review_idx ON event_images (review, created_at) WHERE state = 'ready';
