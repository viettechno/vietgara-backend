-- Rolling back forgets the garage's templates: every document prints with
-- the built-in templates again, a reprint of one first printed with a
-- garage's template included.

-- A print of a garage's template reprints with built-in version 1 (the
-- nearest layout the built-in templates keep for every type and paper).
ALTER TABLE public.print_log NO FORCE ROW LEVEL SECURITY;
UPDATE public.print_log SET template_version = 1 WHERE template_version_id IS NOT NULL;
ALTER TABLE public.print_log FORCE ROW LEVEL SECURITY;

DROP INDEX public.idx_print_log_template_version;

ALTER TABLE public.print_log DROP CONSTRAINT print_log_template_version_fkey;

ALTER TABLE public.print_log DROP COLUMN template_version_id;

ALTER TABLE public.print_templates DROP CONSTRAINT print_templates_active_version_fkey;

DROP TABLE public.print_template_versions;

DROP FUNCTION public.print_template_versions_immutable();

DROP TABLE public.print_templates;
