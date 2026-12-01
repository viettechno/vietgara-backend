-- Release 12.1: receivables becomes a plan feature. A new enum value cannot be
-- used in the transaction that adds it, so it has a migration of its own; the
-- next one (plans.excluded_features) uses it.

ALTER TYPE public.plan_feature ADD VALUE IF NOT EXISTS 'receivables';
