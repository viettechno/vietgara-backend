-- Rolling back restores plans.features (every old value, but inventory and
-- reports when the plan excludes them) and an empty entitlements table: nothing
-- wrote to it that the server read.

ALTER TABLE public.plans
    ADD COLUMN features public.plan_feature[] DEFAULT '{}'::public.plan_feature[] NOT NULL;

UPDATE public.plans
SET features = ARRAY(
    SELECT f::public.plan_feature
    FROM unnest('{customers,quotes,repair_orders,inventory,billing,documents,reports}'::text[]) AS f
    WHERE f <> ALL (plans.excluded_features::text[])
);

ALTER TABLE public.plans DROP CONSTRAINT plans_trial_includes_all;

ALTER TABLE public.plans DROP COLUMN excluded_features;

CREATE TABLE public.entitlements (
    user_id uuid NOT NULL,
    feature public.plan_feature NOT NULL,
    enabled boolean NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by uuid,
    updated_by uuid
);

ALTER TABLE ONLY public.entitlements
    ADD CONSTRAINT entitlements_pkey PRIMARY KEY (user_id, feature);

ALTER TABLE ONLY public.entitlements
    ADD CONSTRAINT entitlements_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

CREATE TRIGGER trigger_entitlements_row_audit BEFORE INSERT OR UPDATE ON public.entitlements FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();
