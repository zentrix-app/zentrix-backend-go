-- Locks withdrawals, then admins: the order in which the server settles a withdrawal. Checked in 000019.
ALTER TABLE withdrawals ADD CONSTRAINT withdrawals_approved_by_fkey FOREIGN KEY (approved_by) REFERENCES admins(id) NOT VALID;
