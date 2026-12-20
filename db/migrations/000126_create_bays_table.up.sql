-- Service bays of a garage (Release 14.3, LLD 12.11, R1): a lift, a paint booth
-- and so on. A booking holds one bay of the type its jobs need for its whole
-- interval. A garage that has no active bay keeps one-slot bookings, so creating
-- the first bay is what turns resources on (R3, R8).
--
-- A bay is never deleted: staff deactivate it, which the application refuses
-- while the bay has future bookings (BAY_IN_USE, R6). The type is the fixed list
-- of pkg/baytype.

CREATE TABLE public.bays (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    garage_id uuid NOT NULL,
    name character varying(60) NOT NULL,
    type character varying(30) NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    created_by uuid,
    updated_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT bays_name_check CHECK ((btrim((name)::text) <> ''::text)),
    CONSTRAINT bays_sort_order_check CHECK (((sort_order >= 0) AND (sort_order <= 1000))),
    CONSTRAINT bays_type_check CHECK (((type)::text = ANY ((ARRAY['lift'::character varying, 'alignment'::character varying, 'wash'::character varying, 'paint_booth'::character varying, 'inspection'::character varying])::text[])))
);

ALTER TABLE ONLY public.bays FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.bays
    ADD CONSTRAINT bays_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.bays
    ADD CONSTRAINT bays_garage_id_id_key UNIQUE (garage_id, id);

ALTER TABLE ONLY public.bays
    ADD CONSTRAINT bays_garage_id_fkey FOREIGN KEY (garage_id) REFERENCES public.garages(id) ON DELETE CASCADE;

CREATE UNIQUE INDEX idx_bays_garage_name_unique ON public.bays USING btree (garage_id, lower((name)::text));

CREATE INDEX idx_bays_garage_order ON public.bays USING btree (garage_id, sort_order, name);

CREATE TRIGGER trigger_bays_row_audit BEFORE INSERT OR UPDATE ON public.bays FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.bays ENABLE ROW LEVEL SECURITY;

CREATE POLICY bays_rls_policy ON public.bays USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY bays_rls_policy ON public.bays IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';
