-- Checks the existing stock movements against the constraints of migration
-- 130. VALIDATE CONSTRAINT takes a SHARE UPDATE EXCLUSIVE lock, so reads and
-- writes go on during the scan. A row that breaks a rule stops the migration,
-- naming the constraint: fix the row, force the version back to 130 and run the
-- migrations again.

ALTER TABLE public.stock_transactions VALIDATE CONSTRAINT stock_transactions_quantity_check;
ALTER TABLE public.stock_transactions VALIDATE CONSTRAINT stock_transactions_entered_quantity_check;
ALTER TABLE public.stock_transactions VALIDATE CONSTRAINT stock_transactions_unit_cost_check;
ALTER TABLE public.stock_transactions VALIDATE CONSTRAINT stock_transactions_average_cost_after_check;
