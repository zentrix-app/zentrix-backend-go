-- Members send ideas and bug reports as support tickets, so they get an answer in the app.
ALTER TABLE support_tickets
    DROP CONSTRAINT support_tickets_category_check,
    ADD CONSTRAINT support_tickets_category_check
        CHECK (category IN ('WITHDRAWAL', 'COMMISSION', 'ACCOUNT', 'FEEDBACK', 'OTHER'));
