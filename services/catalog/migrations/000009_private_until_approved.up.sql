-- A picture is public only once approved. Until then catalog keeps its checked copy in the
-- private bucket and shows it through links that expire.

-- Where this picture's checked files are: in the private bucket while pending or rejected, in
-- the public bucket once approved. Every stored copy gets a fresh name.
ALTER TABLE event_images ADD COLUMN file_key TEXT;

ALTER TABLE event_images DROP CONSTRAINT event_images_ready_has_urls;

-- Pictures stored before this change have no file_key, so this refuses to apply while any
-- exist. Delete them (and upload again) first.
ALTER TABLE event_images ADD CONSTRAINT event_images_ready_has_file
    CHECK (state <> 'ready' OR file_key IS NOT NULL);

-- A public address exists exactly when the picture is checked AND approved. The database now
-- refuses any code that would give an unapproved picture one.
ALTER TABLE event_images ADD CONSTRAINT event_images_public_only_when_approved CHECK (
    CASE WHEN state = 'ready' AND review = 'approved'
         THEN url IS NOT NULL AND thumb_url IS NOT NULL
         ELSE url IS NULL AND thumb_url IS NULL
    END);
