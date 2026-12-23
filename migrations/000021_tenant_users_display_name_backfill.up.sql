-- migrate:no-transaction
-- Copies users.name to people with a single membership, 1000 rows per transaction; safe to run again.
-- One snapshot decides both the name and the single membership, so another tenant's name is never copied.
-- SKIP LOCKED: a batch never waits for a row while holding others, so it cannot deadlock with the server.
DO $$
DECLARE
    batch CONSTANT INT := 1000;
    total BIGINT;
    done BIGINT;
BEGIN
    DROP TABLE IF EXISTS pg_temp.member_names;
    CREATE TEMP TABLE member_names AS
        SELECT row_number() OVER () AS n, m.id, m.name
        FROM (
            SELECT (array_agg(tu.id))[1] AS id, u.name
            FROM tenant_users tu JOIN users u ON u.id = tu.user_id
            WHERE u.name <> ''
            GROUP BY u.id
            HAVING COUNT(*) = 1 AND bool_and(tu.display_name IS NULL)
        ) m;
    CREATE UNIQUE INDEX ON member_names (n);
    ANALYZE member_names;
    SELECT COUNT(*) INTO total FROM member_names;
    COMMIT;

    FOR pass IN 1..60 LOOP
        done := 0;
        WHILE done < total LOOP
            WITH free AS (
                SELECT tu.id, m.name
                FROM member_names m JOIN tenant_users tu ON tu.id = m.id
                WHERE m.n > done AND m.n <= done + batch AND tu.display_name IS NULL
                FOR NO KEY UPDATE OF tu SKIP LOCKED
            )
            UPDATE tenant_users tu SET display_name = free.name FROM free WHERE tu.id = free.id;
            COMMIT;
            done := done + batch;
        END LOOP;
        IF NOT EXISTS (
            SELECT 1 FROM member_names m JOIN tenant_users tu ON tu.id = m.id WHERE tu.display_name IS NULL
        ) THEN
            DROP TABLE member_names;
            RETURN;
        END IF;
        COMMIT;
        PERFORM pg_sleep(1);
        COMMIT;
    END LOOP;
    RAISE EXCEPTION 'display_name backfill: some members stayed locked, run the migration again';
END $$;
