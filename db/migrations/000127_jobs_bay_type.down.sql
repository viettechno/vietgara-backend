ALTER TABLE public.jobs
    DROP CONSTRAINT IF EXISTS jobs_bay_type_check,
    DROP COLUMN IF EXISTS bay_type;
