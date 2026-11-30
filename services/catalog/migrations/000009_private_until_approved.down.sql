-- The older code shows every ready picture by its public address. Pictures awaiting review
-- or rejected have none, so rolling back REMOVES their rows.
ALTER TABLE event_images DROP CONSTRAINT event_images_public_only_when_approved;
ALTER TABLE event_images DROP CONSTRAINT event_images_ready_has_file;
DELETE FROM event_images WHERE state = 'ready' AND url IS NULL;
ALTER TABLE event_images DROP COLUMN file_key;
ALTER TABLE event_images ADD CONSTRAINT event_images_ready_has_urls
    CHECK (state <> 'ready' OR (url IS NOT NULL AND thumb_url IS NOT NULL));
