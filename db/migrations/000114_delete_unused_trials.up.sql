-- The trial starts with the owner's first garage, not at e-mail verification
-- (FR-LIC-01). The trials that verification started for users who never created
-- a garage are removed, with what hangs off them: their payment requests and the
-- credit ledger rows of those requests. Garages are never deleted, only
-- deactivated, so "owns no garage" means the user never had one and the trial
-- was never used. Forward only and idempotent: a second run finds nothing.
--
-- owner_garage_ids() sees every garage of a user past the forced row-level
-- security of garages (which an owner of the schema that is not a superuser
-- would otherwise be bound by).

DELETE FROM public.credit_ledger l
USING public.plan_payment_requests r, public.subscriptions s, public.plans p
WHERE l.plan_payment_request_id = r.id
  AND r.subscription_id = s.id
  AND p.id = s.plan_id
  AND p.code = 'trial'
  AND s.status = 'trial'
  AND s.period_paid_amount = 0
  AND s.credit_balance = 0
  AND NOT EXISTS (SELECT 1 FROM public.owner_garage_ids(s.user_id));

-- The payment requests of a subscription go with it (ON DELETE CASCADE).
DELETE FROM public.subscriptions s
USING public.plans p
WHERE p.id = s.plan_id
  AND p.code = 'trial'
  AND s.status = 'trial'
  AND s.period_paid_amount = 0
  AND s.credit_balance = 0
  AND NOT EXISTS (SELECT 1 FROM public.owner_garage_ids(s.user_id));
