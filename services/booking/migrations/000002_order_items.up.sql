-- seats.order_id says who holds a seat RIGHT NOW and is overwritten when a
-- lapsed hold is re-taken. order_items is the permanent record of what each
-- order asked for, so replay and confirm can detect "my seat was taken".
CREATE TABLE order_items (
    order_id UUID NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    seat_id  UUID NOT NULL REFERENCES seats(id),
    PRIMARY KEY (order_id, seat_id)
);
CREATE INDEX order_items_seat_id_idx ON order_items (seat_id);
