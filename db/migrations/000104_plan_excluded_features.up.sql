-- Release 12.1, plan features: a plan stores the features it excludes, not the
-- ones it includes, so a feature added later is in every existing plan. The
-- feature catalogue is inventory, receivables and reports; the five old values
-- (customers, quotes, repair_orders, billing, documents) are core now and stay
-- in the enum, which Postgres cannot shrink, but the application never accepts
-- them ('receivables' is added by the migration before this one: a new enum
-- value cannot be used in the transaction that adds it). The entitlements table was written and never read, and would go stale
-- with every new feature.

ALTER TABLE public.plans
    ADD COLUMN excluded_features public.plan_feature[] DEFAULT '{}'::public.plan_feature[] NOT NULL;

-- A plan that never had inventory or reports keeps excluding it; the trial
-- always includes everything. (Every seeded plan has all seven, so this
-- changes nothing there.)
UPDATE public.plans
SET excluded_features = ARRAY(
    SELECT f::public.plan_feature
    FROM unnest('{inventory,reports}'::text[]) AS f
    WHERE f <> ALL (plans.features::text[])
)
WHERE code <> 'trial';

ALTER TABLE public.plans DROP COLUMN features;

ALTER TABLE public.plans
    ADD CONSTRAINT plans_trial_includes_all CHECK (code <> 'trial' OR cardinality(excluded_features) = 0);

DROP TABLE public.entitlements;
