import psycopg


def resolve_player(cur: psycopg.Cursor, espn_id: int, name: str, position: str) -> int:
    """Return the internal row, reusing a verified Sleeper row when possible."""
    lookup = "SELECT id FROM players WHERE espn_id = %s AND espn_id <> 0"
    cur.execute(lookup, (espn_id,))
    existing = cur.fetchone()
    if existing:
        return existing[0]

    # A concurrent ESPN insert can win the unique key before the promotion.
    # The savepoint keeps the surrounding import transaction usable.
    try:
        with cur.connection.transaction():
            cur.execute(
                """
                UPDATE players p SET espn_id = c.espn_id, updated_at = NOW()
                FROM sleeper_player_identity_candidates c
                WHERE c.espn_id = %s AND c.espn_id <> 0 AND c.conflict = ''
                  AND p.sleeper_id = c.sleeper_id
                  AND p.espn_id = 0 AND p.deleted_at IS NULL
                  AND (
                    c.reviewed OR c.espn_id < 0
                    OR (player_identity_name_key(c.full_name) <> ''
                        AND player_identity_name_key(c.full_name) = player_identity_name_key(%s))
                  )
                  AND (
                    player_identity_position_key(%s) IN ('', player_identity_position_key(c.position))
                    OR player_identity_position_key(c.position) = ''
                  )
                RETURNING p.id
                """,
                (espn_id, name, position),
            )
            promoted = cur.fetchone()
            if promoted:
                return promoted[0]
    except psycopg.errors.UniqueViolation:
        cur.execute(lookup, (espn_id,))
        existing = cur.fetchone()
        if existing:
            return existing[0]
        raise

    cur.execute(
        """
        INSERT INTO players (espn_id, name, position, status, created_at, updated_at)
        VALUES (%s, %s, %s, 'active', NOW(), NOW())
        ON CONFLICT (espn_id) WHERE espn_id <> 0 DO NOTHING
        RETURNING id
        """,
        (espn_id, name, position),
    )
    created = cur.fetchone()
    if created:
        return created[0]

    # Another writer committed the ESPN row while the insert was waiting.
    cur.execute(lookup, (espn_id,))
    existing = cur.fetchone()
    if existing:
        return existing[0]
    raise psycopg.OperationalError(f"ESPN player {espn_id} disappeared during identity resolution")
