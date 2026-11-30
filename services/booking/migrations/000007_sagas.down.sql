-- Dropping saga_refunds forgets refunds that are still owed: check it is empty of pending rows first.
DROP TABLE saga_refunds;
DROP TABLE booking_sagas;
