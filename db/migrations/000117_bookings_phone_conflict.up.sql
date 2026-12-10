-- Release 14.1 (LLD 12.6, D7, D35): a public booking whose typed phone belongs to
-- another customer of the garage is not attached to that phone, and is flagged
-- for staff with the customer that owns it. There is no foreign key: the flag is
-- a hint for staff and must never stop the other customer from being deleted.

ALTER TABLE public.bookings
    ADD COLUMN phone_conflict_customer_id uuid;
