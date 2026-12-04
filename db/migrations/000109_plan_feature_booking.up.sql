-- Release 14.0: booking becomes a plan feature (LLD 3.5). A new enum value
-- cannot be used in the transaction that adds it, so it has a migration of its
-- own. Plans store the features they exclude, so booking is already in every
-- existing plan and in the trial; a plan can exclude it as soon as this one has
-- run.

ALTER TYPE public.plan_feature ADD VALUE IF NOT EXISTS 'booking';
