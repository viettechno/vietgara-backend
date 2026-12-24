-- The stock ledger's invariants (Database Design 5.4), enforced by the
-- database as well as by the Inventory use cases: a movement's quantity is
-- positive (its type gives the direction), and costs are never negative.
-- quantity_after is not checked: a part's quantity on hand may go below zero.
--
-- NOT VALID: new rows are checked, existing rows are not scanned, so the
-- ACCESS EXCLUSIVE lock of ADD CONSTRAINT is short. Migration 131 validates the
-- existing rows; it is a separate file because golang-migrate runs a file as
-- one transaction, which would hold this lock for the whole scan.

ALTER TABLE public.stock_transactions
    ADD CONSTRAINT stock_transactions_quantity_check CHECK (quantity > 0) NOT VALID,
    ADD CONSTRAINT stock_transactions_entered_quantity_check CHECK (entered_quantity IS NULL OR entered_quantity > 0) NOT VALID,
    ADD CONSTRAINT stock_transactions_unit_cost_check CHECK (unit_cost IS NULL OR unit_cost >= 0) NOT VALID,
    ADD CONSTRAINT stock_transactions_average_cost_after_check CHECK (average_cost_after >= 0) NOT VALID;
