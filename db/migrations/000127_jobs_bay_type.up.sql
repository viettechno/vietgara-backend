-- Release 14.3 (LLD 12.11, R1): the type of bay a job needs, so a booking holds a
-- bay of that type for the job's duration. NULL means the job needs no bay. The
-- Catalogue module owns the column; the values are the fixed list of
-- pkg/baytype, the same as bays.type.

ALTER TABLE public.jobs
    ADD COLUMN bay_type character varying(30),
    ADD CONSTRAINT jobs_bay_type_check CHECK (((bay_type IS NULL) OR ((bay_type)::text = ANY ((ARRAY['lift'::character varying, 'alignment'::character varying, 'wash'::character varying, 'paint_booth'::character varying, 'inspection'::character varying])::text[]))));
