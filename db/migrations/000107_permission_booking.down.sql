-- Postgres cannot drop an enum value: 'booking.read' and 'booking.write' stay in
-- the permission enum, unused once the next migration is rolled back.

SELECT 1;
