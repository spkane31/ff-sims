-- +goose Up
CREATE TABLE reviewed_player_identities (
    espn_id bigint PRIMARY KEY CHECK (espn_id <> 0),
    sleeper_id text NOT NULL UNIQUE CHECK (sleeper_id <> ''),
    source text NOT NULL
);

-- Defenses verified in the initial duplicate cleanup. Athlete pairs were checked
-- against public ESPN 2026 regular-season team rosters and Sleeper's NFL player
-- feed by unique name and birth date, then checked for team, position and recent
-- snaps (weeks 10–12). The documented comparison holds one position dispute.
INSERT INTO reviewed_player_identities (espn_id, sleeper_id, source) VALUES
    (-16001, 'ATL', 'verified_defense'),
    (-16002, 'BUF', 'verified_defense'),
    (-16003, 'CHI', 'verified_defense'),
    (-16004, 'CIN', 'verified_defense'),
    (-16005, 'CLE', 'verified_defense'),
    (-16006, 'DAL', 'verified_defense'),
    (-16007, 'DEN', 'verified_defense'),
    (-16008, 'DET', 'verified_defense'),
    (-16009, 'GB', 'verified_defense'),
    (-16010, 'TEN', 'verified_defense'),
    (-16011, 'IND', 'verified_defense'),
    (-16012, 'KC', 'verified_defense'),
    (-16013, 'LV', 'verified_defense'),
    (-16014, 'LAR', 'verified_defense'),
    (-16015, 'MIA', 'verified_defense'),
    (-16016, 'MIN', 'verified_defense'),
    (-16017, 'NE', 'verified_defense'),
    (-16018, 'NO', 'verified_defense'),
    (-16019, 'NYG', 'verified_defense'),
    (-16020, 'NYJ', 'verified_defense'),
    (-16021, 'PHI', 'verified_defense'),
    (-16022, 'ARI', 'verified_defense'),
    (-16023, 'PIT', 'verified_defense'),
    (-16024, 'LAC', 'verified_defense'),
    (-16025, 'SF', 'verified_defense'),
    (-16026, 'SEA', 'verified_defense'),
    (-16027, 'TB', 'verified_defense'),
    (-16028, 'WAS', 'verified_defense'),
    (-16029, 'CAR', 'verified_defense'),
    (-16030, 'JAX', 'verified_defense'),
    (-16033, 'BAL', 'verified_defense'),
    (-16034, 'HOU', 'verified_defense'),
    (3149687, '11370', '2026_roster_review'),
    (3676833, '8917', '2026_roster_review'),
    (3926231, '8414', '2026_roster_review'),
    (3929914, '8025', '2026_roster_review'),
    (4034779, '8484', '2026_roster_review'),
    (4034948, '7531', '2026_roster_review'),
    (4035537, '7720', '2026_roster_review'),
    (4039160, '7602', '2026_roster_review'),
    (4040612, '7842', '2026_roster_review'),
    (4048228, '7716', '2026_roster_review'),
    (4239944, '7535', '2026_roster_review'),
    (4240472, '7828', '2026_roster_review'),
    (4241263, '8127', '2026_roster_review'),
    (4241374, '8177', '2026_roster_review'),
    (4241424, '7595', '2026_roster_review'),
    (4241476, '11377', '2026_roster_review'),
    (4241961, '8181', '2026_roster_review'),
    (4242392, '7891', '2026_roster_review'),
    (4243003, '8195', '2026_roster_review'),
    (4243176, '11280', '2026_roster_review'),
    (4244049, '7536', '2026_roster_review'),
    (4244856, '7746', '2026_roster_review'),
    (4245144, '8250', '2026_roster_review'),
    (4249417, '8117', '2026_roster_review'),
    (4249624, '8523', '2026_roster_review'),
    (4259305, '8204', '2026_roster_review'),
    (4360290, '10224', '2026_roster_review'),
    (4360637, '11911', '2026_roster_review'),
    (4360739, '7812', '2026_roster_review'),
    (4360763, '11157', '2026_roster_review'),
    (4360967, '11593', '2026_roster_review'),
    (4360978, '12357', '2026_roster_review'),
    (4361088, '11942', '2026_roster_review'),
    (4361112, '11820', '2026_roster_review'),
    (4361372, '8145', '2026_roster_review'),
    (4361988, '8170', '2026_roster_review'),
    (4362018, '11201', '2026_roster_review'),
    (4362477, '10234', '2026_roster_review'),
    (4362748, '8208', '2026_roster_review'),
    (4366963, '11574', '2026_roster_review'),
    (4367567, '8254', '2026_roster_review'),
    (4369886, '7521', '2026_roster_review'),
    (4372026, '10210', '2026_roster_review'),
    (4372096, '10871', '2026_roster_review'),
    (4372505, '10227', '2026_roster_review'),
    (4372716, '11320', '2026_roster_review'),
    (4372780, '7694', '2026_roster_review'),
    (4374045, '8227', '2026_roster_review'),
    (4382466, '8180', '2026_roster_review'),
    (4383396, '11510', '2026_roster_review'),
    (4383440, '11433', '2026_roster_review'),
    (4384852, '13264', '2026_roster_review'),
    (4386544, '11168', '2026_roster_review'),
    (4401805, '8527', '2026_roster_review'),
    (4426496, '11599', '2026_roster_review'),
    (4426844, '10231', '2026_roster_review'),
    (4426948, '11650', '2026_roster_review'),
    (4427278, '11306', '2026_roster_review'),
    (4428119, '9510', '2026_roster_review'),
    (4428512, '11648', '2026_roster_review'),
    (4429020, '12773', '2026_roster_review'),
    (4429299, '12543', '2026_roster_review'),
    (4429684, '11762', '2026_roster_review'),
    (4430656, '13075', '2026_roster_review'),
    (4430684, '12079', '2026_roster_review'),
    (4430802, '9479', '2026_roster_review'),
    (4430841, '13272', '2026_roster_review'),
    (4431196, '12817', '2026_roster_review'),
    (4431210, '12889', '2026_roster_review'),
    (4431342, '13011', '2026_roster_review'),
    (4431346, '13013', '2026_roster_review'),
    (4431465, '13295', '2026_roster_review'),
    (4431466, '12634', '2026_roster_review'),
    (4431487, '12482', '2026_roster_review'),
    (4431562, '12738', '2026_roster_review'),
    (4431574, '13349', '2026_roster_review'),
    (4431588, '11600', '2026_roster_review'),
    (4432260, '13324', '2026_roster_review'),
    (4433959, '13121', '2026_roster_review'),
    (4433971, '12494', '2026_roster_review'),
    (4565185, '12496', '2026_roster_review'),
    (4569371, '11608', '2026_roster_review'),
    (4569547, '13151', '2026_roster_review'),
    (4569609, '9220', '2026_roster_review'),
    (4573699, '12658', '2026_roster_review'),
    (4575665, '11616', '2026_roster_review'),
    (4576297, '11603', '2026_roster_review'),
    (4590292, '12715', '2026_roster_review'),
    (4597703, '12497', '2026_roster_review'),
    (4601080, '12472', '2026_roster_review'),
    (4603186, '12483', '2026_roster_review'),
    (4605951, '13270', '2026_roster_review'),
    (4613104, '11617', '2026_roster_review'),
    (4613202, '12547', '2026_roster_review'),
    (4635009, '13770', '2026_roster_review'),
    (4682509, '13825', '2026_roster_review'),
    (4682648, '13285', '2026_roster_review'),
    (4683151, '13333', '2026_roster_review'),
    (4683153, '13402', '2026_roster_review'),
    (4683243, '12473', '2026_roster_review'),
    (4685116, '14026', '2026_roster_review'),
    (4685246, '13405', '2026_roster_review'),
    (4685307, '13338', '2026_roster_review'),
    (4685350, '12531', '2026_roster_review'),
    (4685397, '12467', '2026_roster_review'),
    (4685413, '13303', '2026_roster_review'),
    (4685477, '13403', '2026_roster_review'),
    (4685489, '13419', '2026_roster_review'),
    (4685504, '13322', '2026_roster_review'),
    (4685540, '13580', '2026_roster_review'),
    (4685555, '13288', '2026_roster_review'),
    (4686248, '13299', '2026_roster_review'),
    (4686612, '12509', '2026_roster_review'),
    (4686728, '12502', '2026_roster_review'),
    (4688552, '12765', '2026_roster_review'),
    (4690013, '11570', '2026_roster_review'),
    (4690923, '11596', '2026_roster_review'),
    (4692590, '9497', '2026_roster_review'),
    (4693370, '13433', '2026_roster_review'),
    (4694237, '13200', '2026_roster_review'),
    (4695193, '12542', '2026_roster_review'),
    (4695404, '11571', '2026_roster_review'),
    (4695705, '13307', '2026_roster_review'),
    (4696882, '11629', '2026_roster_review'),
    (4698253, '12969', '2026_roster_review'),
    (4698597, '13533', '2026_roster_review'),
    (4699354, '13670', '2026_roster_review'),
    (4700712, '12062', '2026_roster_review'),
    (4702559, '13319', '2026_roster_review'),
    (4708049, '12700', '2026_roster_review'),
    (4709392, '12939', '2026_roster_review'),
    (4710855, '12718', '2026_roster_review'),
    (4714379, '13429', '2026_roster_review'),
    (4715355, '13150', '2026_roster_review'),
    (4722908, '8489', '2026_roster_review'),
    (4808759, '13726', '2026_roster_review'),
    (4808839, '12503', '2026_roster_review'),
    (4831959, '13421', '2026_roster_review'),
    (4833029, '13278', '2026_roster_review'),
    (4869132, '13297', '2026_roster_review'),
    (4869748, '13411', '2026_roster_review'),
    (4869961, '13311', '2026_roster_review'),
    (4874509, '12471', '2026_roster_review'),
    (4876006, '8799', '2026_roster_review'),
    (4878695, '13516', '2026_roster_review'),
    (4879276, '13420', '2026_roster_review'),
    (4880236, '13434', '2026_roster_review'),
    (4890373, '13308', '2026_roster_review'),
    (4911851, '12544', '2026_roster_review'),
    (4912218, '13413', '2026_roster_review'),
    (4912274, '11729', '2026_roster_review'),
    (4917427, '13408', '2026_roster_review'),
    (5081335, '13968', '2026_roster_review'),
    (5081338, '13491', '2026_roster_review'),
    (5081999, '13277', '2026_roster_review'),
    (5085189, '13282', '2026_roster_review'),
    (5092508, '13477', '2026_roster_review'),
    (5093923, '12863', '2026_roster_review'),
    (5097554, '11994', '2026_roster_review'),
    (5123663, '12535', '2026_roster_review'),
    (5150247, '13329', '2026_roster_review'),
    (5151317, '13418', '2026_roster_review'),
    (5153650, '13339', '2026_roster_review'),
    (5155825, '13122', '2026_roster_review'),
    (5160110, '13079', '2026_roster_review'),
    (5208518, '11653', '2026_roster_review'),
    (5220680, '13317', '2026_roster_review');

-- +goose StatementBegin
CREATE FUNCTION player_identity_name_key(value text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT regexp_replace(
        regexp_replace(lower(coalesce(value, '')), '\m(jr|sr|ii|iii|iv|v)\M\.?', '', 'g'),
        '[^a-z0-9]', '', 'g');
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION player_identity_position_key(value text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE upper(btrim(coalesce(value, '')))
        WHEN 'D/ST' THEN 'DEF'
        WHEN 'FB' THEN 'RB'
        WHEN 'PK' THEN 'K'
        WHEN 'UNKNOWN' THEN ''
        ELSE upper(btrim(coalesce(value, '')))
    END;
$$;
-- +goose StatementEnd

-- Keep conflicting claims visible to the sync. Both writers use the same pairs.
CREATE VIEW sleeper_player_identity_candidates AS
WITH feed AS (
    SELECT sleeper_player_id AS sleeper_id, coalesce(full_name, '') AS full_name,
           coalesce(position, '') AS position, coalesce(nfl_team, '') AS nfl_team,
           CASE WHEN btrim(espn_id) ~ '^-?[1-9][0-9]{0,18}$' THEN
               CASE WHEN btrim(espn_id)::numeric BETWEEN -9223372036854775808 AND 9223372036854775807
                    THEN btrim(espn_id)::bigint END
           END AS feed_espn_id
    FROM sleeper_players
    WHERE sleeper_player_id <> '' AND full_name IS DISTINCT FROM 'Duplicate Player'
), pairs AS (
    SELECT f.*, coalesce(r.espn_id, f.feed_espn_id, 0) AS espn_id,
           r.espn_id IS NOT NULL AS reviewed,
           CASE
               WHEN r.espn_id <> f.feed_espn_id THEN 'reviewed and Sleeper ESPN IDs disagree'
               WHEN other.sleeper_id <> f.sleeper_id THEN 'ESPN ID reserved for a different reviewed Sleeper ID'
               WHEN coalesce(r.espn_id, f.feed_espn_id) < 0
                    AND player_identity_position_key(f.position) <> 'DEF' THEN 'expected a defense position'
           END AS conflict
    FROM feed f
    LEFT JOIN reviewed_player_identities r ON r.sleeper_id = f.sleeper_id
    LEFT JOIN reviewed_player_identities other ON other.espn_id = f.feed_espn_id
)
SELECT sleeper_id, full_name, position, nfl_team, espn_id, reviewed,
       coalesce(conflict, CASE
           WHEN (espn_id <> 0 AND count(*) OVER (PARTITION BY espn_id) > 1)
             OR (feed_espn_id IS NOT NULL AND count(*) OVER (PARTITION BY feed_espn_id) > 1)
           THEN 'multiple Sleeper IDs claim this ESPN ID'
       END, '') AS conflict
FROM pairs;

-- +goose Down
DROP VIEW sleeper_player_identity_candidates;
DROP FUNCTION player_identity_position_key(text);
DROP FUNCTION player_identity_name_key(text);
DROP TABLE reviewed_player_identities;
