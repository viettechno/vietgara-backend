-- inventory_stock_count_recommendations: a garage whose plan excluded the
-- inventory feature and includes it again should count its stock (Release
-- 12.1): stock changes are not recorded while the feature is excluded. The row
-- marks the moment the plan came back, and goes when a stock count of the
-- garage is completed at or after it.

CREATE TABLE public.inventory_stock_count_recommendations (
    garage_id uuid NOT NULL,
    since timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by uuid
);

ALTER TABLE ONLY public.inventory_stock_count_recommendations FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.inventory_stock_count_recommendations
    ADD CONSTRAINT inventory_stock_count_recommendations_pkey PRIMARY KEY (garage_id);

ALTER TABLE ONLY public.inventory_stock_count_recommendations
    ADD CONSTRAINT inventory_stock_count_recommendations_garage_id_fkey FOREIGN KEY (garage_id) REFERENCES public.garages(id) ON DELETE CASCADE;

CREATE TRIGGER trigger_inventory_stock_count_recommendations_row_audit BEFORE INSERT OR UPDATE ON public.inventory_stock_count_recommendations FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.inventory_stock_count_recommendations ENABLE ROW LEVEL SECURITY;

CREATE POLICY inventory_stock_count_recommendations_rls_policy ON public.inventory_stock_count_recommendations USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY inventory_stock_count_recommendations_rls_policy ON public.inventory_stock_count_recommendations IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';
