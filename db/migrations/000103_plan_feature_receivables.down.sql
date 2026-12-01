-- Postgres cannot drop an enum value: 'receivables' stays in plan_feature,
-- unused once the next migration is rolled back.

SELECT 1;
