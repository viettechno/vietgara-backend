-- Document/Print (Release 13.2, FR-DOC-09): the templates a garage designs.
-- A template is a layout of blocks (JSON, validated by the application, drawn
-- by the server: no markup) of one document type on one paper size. Its draft
-- is edited freely; publishing copies it into an immutable version, which new
-- prints use while the template is active. The print log names the version a
-- print used, so a reprint matches the first print.

CREATE TABLE public.print_templates (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    garage_id uuid NOT NULL,
    document_type character varying(20) NOT NULL,
    paper_size character varying(3) NOT NULL,
    name character varying(60) NOT NULL,
    draft jsonb NOT NULL,
    -- The version new prints use; NULL before the first publish and after a
    -- reset to the built-in template.
    active_version_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by uuid,
    CONSTRAINT print_templates_document_type_check CHECK (((document_type)::text = ANY ((ARRAY['quote'::character varying, 'payment_voucher'::character varying])::text[]))),
    CONSTRAINT print_templates_paper_size_check CHECK (((paper_size)::text = ANY ((ARRAY['A4'::character varying, 'A5'::character varying, 'K80'::character varying, 'K57'::character varying])::text[])))
);

ALTER TABLE ONLY public.print_templates FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.print_templates
    ADD CONSTRAINT print_templates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.print_templates
    ADD CONSTRAINT print_templates_garage_id_id_key UNIQUE (garage_id, id);

ALTER TABLE ONLY public.print_templates
    ADD CONSTRAINT print_templates_garage_type_paper_key UNIQUE (garage_id, document_type, paper_size);

ALTER TABLE ONLY public.print_templates
    ADD CONSTRAINT print_templates_garage_id_fkey FOREIGN KEY (garage_id) REFERENCES public.garages(id) ON DELETE CASCADE;

CREATE TRIGGER trigger_print_templates_row_audit BEFORE INSERT OR UPDATE ON public.print_templates FOR EACH ROW EXECUTE FUNCTION public.set_row_audit();

ALTER TABLE public.print_templates ENABLE ROW LEVEL SECURITY;

CREATE POLICY print_templates_rls_policy ON public.print_templates USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY print_templates_rls_policy ON public.print_templates IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';

CREATE TABLE public.print_template_versions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    garage_id uuid NOT NULL,
    template_id uuid NOT NULL,
    version integer NOT NULL,
    layout jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by uuid,
    CONSTRAINT print_template_versions_version_check CHECK ((version > 0))
);

ALTER TABLE ONLY public.print_template_versions FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.print_template_versions
    ADD CONSTRAINT print_template_versions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.print_template_versions
    ADD CONSTRAINT print_template_versions_garage_id_id_key UNIQUE (garage_id, id);

ALTER TABLE ONLY public.print_template_versions
    ADD CONSTRAINT print_template_versions_template_version_key UNIQUE (template_id, version);

ALTER TABLE ONLY public.print_template_versions
    ADD CONSTRAINT print_template_versions_template_fkey FOREIGN KEY (garage_id, template_id) REFERENCES public.print_templates(garage_id, id) ON DELETE CASCADE;

CREATE TRIGGER trigger_print_template_versions_created_audit BEFORE INSERT ON public.print_template_versions FOR EACH ROW EXECUTE FUNCTION public.set_created_audit();

-- A published version is never changed: a document printed with it must
-- reprint the same.
CREATE FUNCTION public.print_template_versions_immutable() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION 'a published print template version cannot be changed';
END;
$$;

CREATE TRIGGER trigger_print_template_versions_immutable BEFORE UPDATE ON public.print_template_versions FOR EACH ROW EXECUTE FUNCTION public.print_template_versions_immutable();

-- Like the print log: the application never changes or removes a version.
REVOKE UPDATE, DELETE ON public.print_template_versions FROM vietgara_app;

ALTER TABLE public.print_template_versions ENABLE ROW LEVEL SECURITY;

CREATE POLICY print_template_versions_rls_policy ON public.print_template_versions USING ((garage_id = public.app_current_garage_id())) WITH CHECK ((garage_id = public.app_current_garage_id()));

COMMENT ON POLICY print_template_versions_rls_policy ON public.print_template_versions IS 'Restricts access to the transaction''s garage (app.current_garage_id, see app_current_garage_id()).';

ALTER TABLE ONLY public.print_templates
    ADD CONSTRAINT print_templates_active_version_fkey FOREIGN KEY (garage_id, active_version_id) REFERENCES public.print_template_versions(garage_id, id);

-- The version of a garage's template a print used; NULL for a built-in
-- template (template_version is then the built-in version).
ALTER TABLE public.print_log ADD COLUMN template_version_id uuid;

ALTER TABLE ONLY public.print_log
    ADD CONSTRAINT print_log_template_version_fkey FOREIGN KEY (garage_id, template_version_id) REFERENCES public.print_template_versions(garage_id, id);

-- The foreign key's lookup when a version is deleted (with its garage).
CREATE INDEX idx_print_log_template_version ON public.print_log USING btree (garage_id, template_version_id) WHERE (template_version_id IS NOT NULL);
