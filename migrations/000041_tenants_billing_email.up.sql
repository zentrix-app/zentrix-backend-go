-- Where issued invoices are emailed; empty means they are not.
ALTER TABLE tenants ADD COLUMN billing_email VARCHAR(255) NOT NULL DEFAULT '';
