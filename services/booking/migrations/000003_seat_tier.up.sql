-- The seat tier (recliner, prime, ...) the show price came from. Shown on the
-- seat map. NULL for seats created before tiers existed.
ALTER TABLE seats ADD COLUMN tier TEXT;
