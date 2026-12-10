-- Release 14.1 (LLD 12.15 D12): the garage's switch "Show reference prices on the
-- booking page". Off by default: the public page then shows no price.

ALTER TABLE public.booking_settings
    ADD COLUMN show_reference_prices boolean DEFAULT false NOT NULL;
