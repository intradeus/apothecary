-- How a sized sandbox's CPU is reserved on a cluster: strict reserves all of
-- it (request = limit), shared a quarter (the packing before this column).
-- An instance that saved its limits before this column reads as strict.

ALTER TABLE instance_limits
    ADD COLUMN sandbox_cpu_reservation text NOT NULL DEFAULT 'strict'
        CHECK (sandbox_cpu_reservation IN ('strict', 'shared'));
