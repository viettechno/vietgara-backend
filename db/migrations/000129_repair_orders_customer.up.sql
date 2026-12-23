-- Who a repair order was made for (FR-CUS-05, FR-CAPP-02). A vehicle can
-- change owner (FR-CUS-09), so the vehicle's current owner does not answer
-- that; the order and, through it, its settlement must. Nullable so that the
-- previous release can still insert during a rollout or after a rollback; an
-- order without a customer is shown to no customer.

ALTER TABLE public.repair_orders ADD COLUMN customer_id uuid;

-- The tables force row-level security, which would hide every row from the
-- backfill: lift it for this statement only. The row audit trigger would
-- stamp every order as updated now.
ALTER TABLE public.repair_orders NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.quotes NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.vehicles NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.audit_log NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.repair_orders DISABLE TRIGGER trigger_repair_orders_row_audit;

-- The quote's customer; for an order without a quote, whoever owned the
-- vehicle when it was created: the previous owner of the first owner change
-- after that, else the current owner.
UPDATE public.repair_orders ro SET customer_id = COALESCE(
    (SELECT q.customer_id FROM public.quotes q WHERE q.garage_id = ro.garage_id AND q.id = ro.quote_id),
    (SELECT (a.before ->> 'customer_id')::uuid FROM public.audit_log a
        WHERE a.garage_id = ro.garage_id AND a.entity_type = 'vehicle' AND a.entity_id = ro.vehicle_id::text
            AND a.action = 'vehicle.owner_changed' AND a.created_at > ro.created_at
        ORDER BY a.created_at LIMIT 1),
    (SELECT v.customer_id FROM public.vehicles v WHERE v.garage_id = ro.garage_id AND v.id = ro.vehicle_id)
);

ALTER TABLE public.repair_orders ENABLE TRIGGER trigger_repair_orders_row_audit;
ALTER TABLE public.audit_log FORCE ROW LEVEL SECURITY;
ALTER TABLE public.vehicles FORCE ROW LEVEL SECURITY;
ALTER TABLE public.quotes FORCE ROW LEVEL SECURITY;
ALTER TABLE public.repair_orders FORCE ROW LEVEL SECURITY;

ALTER TABLE ONLY public.repair_orders
    ADD CONSTRAINT repair_orders_garage_customer_fkey FOREIGN KEY (garage_id, customer_id) REFERENCES public.customers(garage_id, id);

CREATE INDEX idx_repair_orders_customer_id ON public.repair_orders USING btree (garage_id, customer_id);
