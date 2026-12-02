-- An incident remembers the line that normal set when it opened, so it can still be resolved after the old
-- buckets have left the three hour window (review finding: it could stay open forever).
ALTER TABLE incidents ADD COLUMN threshold double precision;
ALTER TABLE incidents ADD COLUMN baseline double precision;
