-- Postgres cannot drop an enum value: 'booking_photo' stays in file_kind, unused
-- once the application that offers it is rolled back.

SELECT 1;
