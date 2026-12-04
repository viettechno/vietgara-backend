-- The trial starts with the owner's first garage, not at e-mail verification
-- (FR-LIC-01). Two data fixes, forward only and idempotent (a second run finds
-- nothing to do):
--
-- 1. The trials that verification started for users who never created a garage
--    are removed, with what hangs off them: their payment requests and the
--    credit ledger rows of those requests. A trial is a subscription still on
--    the trial plan holding no credit, whatever state the expiry job has put it
--    in. One whose owner declared a transfer that no admin has reviewed yet
--    (status submitted) is kept, so no payment is lost; it is used when the
--    owner creates a garage. Garages are never deleted, only deactivated, so
--    "owns no garage" means the user never had one and the trial was never used.
--
-- 2. An owner who has a garage but no subscription (an e-mail verification
--    whose event was never processed) gets a trial now, because nothing starts
--    one on the next request any more.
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
  AND s.credit_balance = 0
  AND NOT EXISTS (SELECT 1 FROM public.owner_garage_ids(s.user_id))
  AND NOT EXISTS (SELECT 1 FROM public.plan_payment_requests q WHERE q.subscription_id = s.id AND q.status = 'submitted');

-- The payment requests of a subscription go with it (ON DELETE CASCADE).
DELETE FROM public.subscriptions s
USING public.plans p
WHERE p.id = s.plan_id
  AND p.code = 'trial'
  AND s.credit_balance = 0
  AND NOT EXISTS (SELECT 1 FROM public.owner_garage_ids(s.user_id))
  AND NOT EXISTS (SELECT 1 FROM public.plan_payment_requests q WHERE q.subscription_id = s.id AND q.status = 'submitted');

INSERT INTO public.subscriptions (user_id, plan_id, status, trial_end_at, current_period_start, current_period_end)
SELECT u.id, p.id, 'trial', now() + make_interval(days => p.trial_days), now(), now() + make_interval(days => p.trial_days)
FROM public.users u
CROSS JOIN public.plans p
WHERE p.code = 'trial'
  AND p.trial_days IS NOT NULL
  AND EXISTS (SELECT 1 FROM public.owner_garage_ids(u.id))
  AND NOT EXISTS (SELECT 1 FROM public.subscriptions s WHERE s.user_id = u.id)
ON CONFLICT (user_id) DO NOTHING;
