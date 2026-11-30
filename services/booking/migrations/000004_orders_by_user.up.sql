-- "My bookings": newest first per user, keyset-paginated on (created_at, id).
CREATE INDEX orders_user_created_idx ON orders (user_id, created_at DESC, id DESC);
