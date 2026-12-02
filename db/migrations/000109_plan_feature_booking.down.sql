-- Postgres cannot drop an enum value: 'booking' stays in plan_feature, unused
-- once the application that offers it is rolled back.

SELECT 1;
