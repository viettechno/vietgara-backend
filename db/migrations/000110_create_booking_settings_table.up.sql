-- Booking settings (Release 14.0, FR-BKG-01): one row per garage. working_hours
-- maps an ISO weekday ("1" Monday to "7" Sunday) to its ranges, for example
-- {"1": [{"start": "08:00", "end": "12:00"}]}; a missing weekday is closed.
-- The slug is the address of the public page (Release 14.1).

CREATE TABLE public.booking_settings (
    garage_id uuid NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    slug character varying(60),
    working_hours jsonb DEFAULT '{}'::jsonb NOT NULL,
    slot_minutes integer DEFAULT 60 NOT NULL,
    capacity_per_slot integer DEFAULT 2 NOT NULL,
    min_lead_minutes integer DEFAULT 120 NOT NULL,
    max_advance_days integer DEFAULT 30 NOT NULL,
    cancel_window_minutes integer DEFAULT 120 NOT NULL,
    auto_confirm boolean DEFAULT false NOT NULL,
    manual_after_no_shows boolean DEFAULT false NOT NULL,
    created_by uuid,
    updated_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT booking_settings_slug_check CHECK (((slug)::text ~ '^[a-z0-9-]{3,60}$'::text)),
    CONSTRAINT booking_settings_working_hours_check CHECK ((jsonb_typeof(working_hours) = 'object'::text)),
    CONSTRAINT booking_settings_slot_check CHECK (((slot_minutes >= 15) AND (slot_minutes <= 240))),
    CONSTRAINT booking_settings_capacity_check CHECK (((capacity_per_slot >= 1) AND (capacity_per_slot <= 50))),
    CONSTRAINT booking_settings_lead_check CHECK (((min_lead_minutes >= 0) AND (min_lead_minutes <= 10080))),
    CONSTRAINT booking_settings_advance_check CHECK (((max_advance_days >= 1) AND (max_advance_days <= 180))),
    CONSTRAINT booking_settings_cancel_window_check CHECK (((cancel_window_minutes >= 0) AND (cancel_window_minutes <= 10080)))
);

ALTER TABLE ONLY public.booking_settings FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.booking_settings
    ADD CONSTRAINT booking_settings_pkey PRIMARY KEY (garage_id);

ALTER TABLE ONLY public.booking_settings
    ADD CONSTRAINT booking_settings_garage_id_fkey FOREIGN KEY (garage_id) REFERENCES public.garages(id) ON DELETE CASCADE;

CREATE UNIQUE INDEX idx_booking_settings_slug_unique ON public.booking_settings USING btree (lower((slug)::text)) WHERE (slug IS NOT NULL);

CREATE TRIGGER trigger_booking_settings_row_audit BEFORE INSERT OR UPDATE ON public.booking_settings FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.booking_settings ENABLE ROW LEVEL SECURITY;

CREATE POLICY booking_settings_rls_policy ON public.booking_settings USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY booking_settings_rls_policy ON public.booking_settings IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';
