-- Bookings (Release 14.0, FR-BKG-05; LLD Section 12.2). Every column of the
-- design is here, including the ones the public page (14.1) and the lifecycle
-- (14.2) fill: contact_hash, hold_expires_at, locale, reminder_sent_at,
-- rescheduled_at and the conversion link. The bay and the technician join with
-- Release 14.3.
--
-- customer_id and vehicle_id are nullable only while a public booking waits for
-- its e-mail to be verified. A booking is a reference like a quote (FR-CAT-07,
-- D31): the foreign keys restrict the delete of the customer or the vehicle, so
-- the application deactivates them instead.

CREATE TYPE public.booking_status AS ENUM (
    'pending_verification',
    'requested',
    'confirmed',
    'rejected',
    'arrived',
    'converted',
    'cancelled',
    'no_show'
);

CREATE TYPE public.booking_source AS ENUM (
    'public',
    'staff',
    'app'
);

CREATE TABLE public.bookings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    garage_id uuid NOT NULL,
    status public.booking_status NOT NULL,
    source public.booking_source NOT NULL,
    starts_at timestamp with time zone NOT NULL,
    ends_at timestamp with time zone NOT NULL,
    customer_id uuid,
    vehicle_id uuid,
    contact_name character varying(100) DEFAULT ''::character varying NOT NULL,
    contact_email character varying(255),
    contact_phone character varying(20),
    contact_hash bytea,
    vehicle_plate character varying(20) DEFAULT ''::character varying NOT NULL,
    job_ids uuid[] NOT NULL,
    description character varying(1000) DEFAULT ''::character varying NOT NULL,
    hold_expires_at timestamp with time zone,
    locale character varying(5) DEFAULT 'vi'::character varying NOT NULL,
    confirmed_at timestamp with time zone,
    arrived_at timestamp with time zone,
    reminder_sent_at timestamp with time zone,
    rescheduled_at timestamp with time zone,
    cancelled_by character varying(10),
    status_reason character varying(500),
    converted_to_type character varying(20),
    converted_to_id uuid,
    created_by uuid,
    updated_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT bookings_range_check CHECK ((ends_at > starts_at)),
    CONSTRAINT bookings_job_ids_check CHECK (((cardinality(job_ids) >= 1) AND (cardinality(job_ids) <= 10))),
    CONSTRAINT bookings_customer_check CHECK (((customer_id IS NOT NULL) OR (status = 'pending_verification'::public.booking_status))),
    CONSTRAINT bookings_cancelled_by_check CHECK (((cancelled_by IS NULL) OR ((cancelled_by)::text = ANY ((ARRAY['customer'::character varying, 'staff'::character varying])::text[])))),
    CONSTRAINT bookings_converted_type_check CHECK (((converted_to_type IS NULL) OR ((converted_to_type)::text = ANY ((ARRAY['quote'::character varying, 'repair_order'::character varying])::text[]))))
);

ALTER TABLE ONLY public.bookings FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_garage_id_id_key UNIQUE (garage_id, id);

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_garage_id_fkey FOREIGN KEY (garage_id) REFERENCES public.garages(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_garage_customer_fkey FOREIGN KEY (garage_id, customer_id) REFERENCES public.customers(garage_id, id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_garage_vehicle_fkey FOREIGN KEY (garage_id, vehicle_id) REFERENCES public.vehicles(garage_id, id) ON DELETE RESTRICT;

CREATE INDEX idx_bookings_garage_starts ON public.bookings USING btree (garage_id, starts_at);

CREATE INDEX idx_bookings_garage_ends ON public.bookings USING btree (garage_id, ends_at);

CREATE INDEX idx_bookings_contact_open ON public.bookings USING btree (contact_hash) WHERE (status = ANY (ARRAY['requested'::public.booking_status, 'confirmed'::public.booking_status]));

CREATE INDEX idx_bookings_converted ON public.bookings USING btree (garage_id, converted_to_type, converted_to_id);

CREATE INDEX idx_bookings_customer ON public.bookings USING btree (garage_id, customer_id);

CREATE INDEX idx_bookings_vehicle ON public.bookings USING btree (garage_id, vehicle_id);

CREATE TRIGGER trigger_bookings_row_audit BEFORE INSERT OR UPDATE ON public.bookings FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.bookings ENABLE ROW LEVEL SECURITY;

CREATE POLICY bookings_rls_policy ON public.bookings USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY bookings_rls_policy ON public.bookings IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';
