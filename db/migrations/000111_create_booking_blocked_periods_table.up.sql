-- Holidays and closures of a garage (Release 14.0, FR-BKG-01): no slot that
-- overlaps one is offered. A booking already inside one stays.

CREATE TABLE public.booking_blocked_periods (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    garage_id uuid NOT NULL,
    starts_at timestamp with time zone NOT NULL,
    ends_at timestamp with time zone NOT NULL,
    reason character varying(200) DEFAULT ''::character varying NOT NULL,
    created_by uuid,
    updated_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT booking_blocked_periods_range_check CHECK ((ends_at > starts_at))
);

ALTER TABLE ONLY public.booking_blocked_periods FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.booking_blocked_periods
    ADD CONSTRAINT booking_blocked_periods_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.booking_blocked_periods
    ADD CONSTRAINT booking_blocked_periods_garage_id_fkey FOREIGN KEY (garage_id) REFERENCES public.garages(id) ON DELETE CASCADE;

CREATE INDEX idx_booking_blocked_periods_garage_range ON public.booking_blocked_periods USING btree (garage_id, starts_at, ends_at);

CREATE TRIGGER trigger_booking_blocked_periods_row_audit BEFORE INSERT OR UPDATE ON public.booking_blocked_periods FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.booking_blocked_periods ENABLE ROW LEVEL SECURITY;

CREATE POLICY booking_blocked_periods_rls_policy ON public.booking_blocked_periods USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY booking_blocked_periods_rls_policy ON public.booking_blocked_periods IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';
