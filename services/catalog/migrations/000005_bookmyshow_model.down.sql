-- Not reversible without data loss (shows are rebuilt); down drops the new tables.
DROP TABLE IF EXISTS show_prices;
DROP TABLE IF EXISTS shows;
DROP TABLE IF EXISTS screens;
ALTER TABLE events DROP COLUMN IF EXISTS poster_url;
ALTER TABLE venues DROP COLUMN IF EXISTS partner_id;
ALTER TABLE venues DROP COLUMN IF EXISTS city_id;
DROP TABLE IF EXISTS cities;
