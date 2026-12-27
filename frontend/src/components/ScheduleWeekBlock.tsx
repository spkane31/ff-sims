import Link from "next/link";
import type { Matchup } from "@/types/models";
import type { TeamRecord } from "@/utils/schedule-weeks";
import type { MatchupProjection } from "@/utils/matchup-projections";

interface ScheduleWeekBlockProps {
  leagueId: number;
  label: string;
  games: Matchup[];
  records: Map<number, TeamRecord>;
  highlightTeamId: number | null;
  /** Best-lineup projection for an upcoming game, preferred over ESPN's. */
  projectionFor?: (game: Matchup) => MatchupProjection | null;
}

function formatRecord(record?: TeamRecord): string {
  if (!record) return "";
  return `(${record.wins}-${record.losses}-${record.ties})`;
}

function formatScore(
  game: Matchup,
  side: "home" | "away",
  projection: MatchupProjection | null
): string {
  if (game.completed) {
    return (side === "home" ? game.homeScore : game.awayScore).toFixed(2);
  }
  if (projection) return projection[side].toFixed(2);
  const projected =
    side === "home" ? game.homeProjectedScore : game.awayProjectedScore;
  return projected > 0 ? projected.toFixed(2) : "--";
}

// One ESPN-style week table: away team and score on the left, home score and
// team on the right, with the winner bolded and an arrow pointing at them.
export default function ScheduleWeekBlock({
  leagueId,
  label,
  games,
  records,
  highlightTeamId,
  projectionFor,
}: ScheduleWeekBlockProps) {
  const projections = new Map(
    games.map((game) => [game.id, projectionFor?.(game) ?? null])
  );
  // A two-week championship is projected over both of its scoring weeks.
  const span = Array.from(projections.values()).find(
    (p) => p !== null && p.lastWeek > p.firstWeek
  );
  return (
    <section>
      <h3
        className="text-lg font-bold mb-2"
        style={{ color: "var(--text-primary)" }}
      >
        {label}
        {span && (
          <span
            className="ml-2 text-sm font-normal"
            style={{ color: "var(--text-muted)" }}
          >
            Projected over Weeks {span.firstWeek}–{span.lastWeek}
          </span>
        )}
      </h3>
      <div
        className="overflow-x-auto border-t"
        style={{ borderColor: "var(--border-subtle)" }}
      >
        <table className="w-full text-sm table-fixed min-w-[560px]">
          <thead>
            <tr
              className="text-xs uppercase tracking-wide"
              style={{ color: "var(--text-muted)" }}
            >
              <th className="text-left font-medium py-2 px-2">Away Team</th>
              <th className="text-right font-medium py-2 px-2 w-24">Score</th>
              <th className="w-4" aria-hidden />
              <th className="text-left font-medium py-2 px-2 w-24">Score</th>
              <th className="text-right font-medium py-2 px-2">Home Team</th>
            </tr>
          </thead>
          <tbody>
            {games.map((game) => {
              const awayWon = game.completed && game.awayScore > game.homeScore;
              const homeWon = game.completed && game.homeScore > game.awayScore;
              const scoreHref = `/league/${leagueId}/schedule/${game.id}`;
              const team = (side: "home" | "away") => {
                const id =
                  side === "home" ? game.homeTeamESPNID : game.awayTeamESPNID;
                const name =
                  side === "home" ? game.homeTeamName : game.awayTeamName;
                const highlighted = highlightTeamId === id;
                const nameLink = (
                  <Link
                    href={`/league/${leagueId}/teams/${id}`}
                    className="hover:underline"
                    style={{
                      color: "var(--action-primary)",
                      fontWeight: highlighted ? 700 : 400,
                    }}
                  >
                    {name}
                  </Link>
                );
                const record = (
                  <span style={{ color: "var(--text-muted)" }}>
                    {formatRecord(records.get(id))}
                  </span>
                );
                return side === "away" ? (
                  <span className="inline-flex gap-1.5 flex-wrap">
                    {nameLink} {record}
                  </span>
                ) : (
                  <span className="inline-flex gap-1.5 flex-wrap justify-end">
                    {record} {nameLink}
                  </span>
                );
              };

              return (
                <tr
                  key={game.id}
                  className="border-t"
                  style={{ borderColor: "var(--border-subtle)" }}
                >
                  <td className="py-2.5 px-2">{team("away")}</td>
                  <td className="py-2.5 px-2 text-right tabular-nums">
                    <Link
                      href={scoreHref}
                      className="hover:underline"
                      style={{
                        color: game.completed
                          ? "var(--action-primary)"
                          : "var(--text-muted)",
                        fontWeight: awayWon ? 700 : 400,
                      }}
                    >
                      {formatScore(game, "away", projections.get(game.id) ?? null)}
                    </Link>
                  </td>
                  <td
                    className="text-center text-xs"
                    style={{ color: "var(--text-primary)" }}
                    aria-hidden
                  >
                    {awayWon ? "◀" : homeWon ? "▶" : ""}
                  </td>
                  <td className="py-2.5 px-2 text-left tabular-nums">
                    <Link
                      href={scoreHref}
                      className="hover:underline"
                      style={{
                        color: game.completed
                          ? "var(--action-primary)"
                          : "var(--text-muted)",
                        fontWeight: homeWon ? 700 : 400,
                      }}
                    >
                      {formatScore(game, "home", projections.get(game.id) ?? null)}
                    </Link>
                  </td>
                  <td className="py-2.5 px-2 text-right">{team("home")}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </section>
  );
}
