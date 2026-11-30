-- Events whose seats may only be used by buyers the waiting room has admitted.
--
-- Booking keeps its OWN copy of this rule. If it asked the waiting room (or its Redis) on each
-- request, an outage there would force a choice between refusing everyone, even for events with
-- no queue, and letting the whole crowd in.
CREATE TABLE event_gates (
    event_id    UUID PRIMARY KEY,                 -- catalog's event; no FK (other database)
    max_tickets INT NOT NULL,                     -- per account, across all shows of the event
    expires_at  TIMESTAMPTZ NOT NULL,             -- the event is open again after this
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT event_gates_max_tickets CHECK (max_tickets BETWEEN 1 AND 10)
);
