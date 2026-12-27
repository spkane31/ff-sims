import Link from "next/link";
import type { Matchup } from "@/types/models";
import type { TeamRecord } from "@/utils/schedule-weeks";

interface ScheduleWeekBlockProps {
  leagueId: number;
  label: string;
  games: Matchup[];
  records: Map<number, TeamRecord>;
  highlightTeamId: number | null;
}

function formatRecord(record?: TeamRecord): string {
  if (!record) return "";
  return `(${record.wins}-${record.losses}-${record.ties})`;
}

function formatScore(game: Matchup, side: "home" | "away"): string {
  if (game.completed) {
    return (side === "home" ? game.homeScore : game.awayScore).toFixed(2);
  }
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
}: ScheduleWeekBlockProps) {
  return (
    <section>
      <h3
        className="text-lg font-bold mb-2"
        style={{ color: "var(--text-primary)" }}
      >
        {label}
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
                      {formatScore(game, "away")}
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
                      {formatScore(game, "home")}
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
