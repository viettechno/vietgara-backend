-- The owner's chain page of Release 14.1 (FR-BKG-11, D15): one slug per owner,
-- at /b/o/{slug}, that lists the owner's garages whose booking is on. It belongs
-- to a user, not to a garage, so row-level security follows the user in scope;
-- the public page reads it through a definer function.

CREATE TABLE public.booking_owner_pages (
    owner_user_id uuid NOT NULL,
    slug character varying(60) NOT NULL,
    created_by uuid,
    updated_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT booking_owner_pages_slug_check CHECK (((slug)::text ~ '^[a-z0-9-]{3,60}$'::text))
);

ALTER TABLE ONLY public.booking_owner_pages FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.booking_owner_pages
    ADD CONSTRAINT booking_owner_pages_pkey PRIMARY KEY (owner_user_id);

ALTER TABLE ONLY public.booking_owner_pages
    ADD CONSTRAINT booking_owner_pages_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES public.users(id) ON DELETE CASCADE;

CREATE UNIQUE INDEX idx_booking_owner_pages_slug_unique ON public.booking_owner_pages USING btree (lower((slug)::text));

CREATE TRIGGER trigger_booking_owner_pages_row_audit BEFORE INSERT OR UPDATE ON public.booking_owner_pages FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.booking_owner_pages ENABLE ROW LEVEL SECURITY;

CREATE POLICY booking_owner_pages_rls_policy ON public.booking_owner_pages USING ((owner_user_id = public.app_current_user_id())) WITH CHECK ((owner_user_id = public.app_current_user_id()));

COMMENT ON POLICY booking_owner_pages_rls_policy ON public.booking_owner_pages IS 'Restricts access to the transaction''s user (app.current_user_id, see app_current_user_id()).';
