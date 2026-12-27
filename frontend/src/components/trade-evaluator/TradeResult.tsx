import EmptyState from "@/components/design-system/EmptyState";
import { FOCUS_RING } from "@/components/design-system/focus-ring";
import type { LineupResult, TeamWeek, TradeEvaluationResponse, TradeTeamResult } from "@/services/tradeEvaluatorService";
import {
  SCORING_OPTIONS,
  formatChange,
  rosterMoveNotes,
  starterRows,
  teamSummary,
} from "@/utils/trade-evaluator";

const PROJECTION_SOURCES: Record<string, string> = { rotowire: "RotoWire" };

export function formatTime(value: string) {
  return new Date(value).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

function formatDate(value: string) {
  return new Date(value).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function changeColor(value: number | null) {
  if (value === null || Math.abs(value) < 0.005) return "var(--text-secondary)";
  return value > 0 ? "var(--status-success-fg)" : "var(--status-danger-fg)";
}

function deadlineText(result: TradeEvaluationResponse) {
  const { status, deadlineAt, hypothetical } = result.tradeDeadline;
  if (status === "passed") {
    const when = deadlineAt ? ` on ${formatDate(deadlineAt)}` : "";
    return `The trade deadline passed${when}${hypothetical ? ", so this result is hypothetical." : "."}`;
  }
  if (status === "open") return deadlineAt ? `Trade deadline: ${formatDate(deadlineAt)}.` : "The trade deadline hasn't passed.";
  return "The trade deadline is unknown.";
}

interface TradeResultProps {
  result: TradeEvaluationResponse;
  playerName: (playerId: number) => string;
  outdated: boolean;
}

function names(ids: number[] | null | undefined, playerName: (id: number) => string) {
  return ids?.length ? ids.map(playerName).join(", ") : "Nobody";
}

function TeamCard({ result, team, playerName }: { result: TradeEvaluationResponse; team: TradeTeamResult; playerName: (id: number) => string }) {
  const summary = teamSummary(result, team.teamId);
  const notes = rosterMoveNotes(team.rosterMoves ?? []);
  const numeric = result.evaluatedWeeks > 0 && result.horizon.status !== "season_over";
  return (
    <section className="flex min-w-0 flex-col gap-3 rounded-xl border border-[var(--border-subtle)] bg-[var(--surface-raised)] p-4">
      <div className="flex items-start justify-between gap-3">
        <h3 className="min-w-0 truncate text-base font-semibold">{team.name}</h3>
        <div className="text-right">
          <div className="text-2xl font-bold tabular-nums" style={{ color: numeric ? changeColor(team.totalChange) : "var(--text-secondary)" }}>
            {summary.total}
          </div>
          <div className="text-xs text-[var(--text-muted)]">{summary.weeks}</div>
        </div>
      </div>
      {summary.caveat && <p className="text-xs font-medium text-[var(--status-warning-fg)]">{summary.caveat}</p>}
      <dl className="grid gap-1 text-sm">
        <div><dt className="inline text-[var(--text-secondary)]">Sends: </dt><dd className="inline">{names(team.sends, playerName)}</dd></div>
        <div><dt className="inline text-[var(--text-secondary)]">Receives: </dt><dd className="inline">{names(team.receives, playerName)}</dd></div>
      </dl>
      {notes.length > 0 && (
        <ul className="flex flex-col gap-1 rounded-md bg-[var(--status-warning-bg)] px-3 py-2 text-xs text-[var(--status-warning-fg)]">
          {notes.map((note) => <li key={note}>{note}</li>)}
        </ul>
      )}
    </section>
  );
}

function Lineup({ title, before, after, playerName }: { title: string; before: LineupResult; after: LineupResult; playerName: (id: number) => string }) {
  const rows = starterRows(before, after, playerName);
  // Starters leaving the lineup are red in Before, starters joining are green in After.
  const cell = (entry: (typeof rows)[number]["before"], marker: string, tone: "danger" | "success") =>
    entry ? (
      <span
        className={entry.moved ? "-mx-1 rounded px-1 font-semibold" : undefined}
        style={entry.moved ? { color: `var(--status-${tone}-fg)`, backgroundColor: `var(--status-${tone}-bg)` } : undefined}
      >
        {entry.moved && <span className="sr-only">{marker} </span>}
        {entry.name}
        <span className={`ml-1 tabular-nums ${entry.moved ? "" : "text-[var(--text-muted)]"}`}>{entry.points === null ? "—" : entry.points.toFixed(2)}</span>
      </span>
    ) : (
      <span className="text-[var(--text-muted)]">Empty</span>
    );
  return (
    <div className="min-w-0">
      <h4 className="mb-2 text-sm font-semibold">{title}</h4>
      <table className="w-full table-fixed text-xs">
        <thead>
          <tr className="text-left text-[var(--text-muted)]">
            <th scope="col" className="w-12 pb-1 font-medium">Slot</th>
            <th scope="col" className="pb-1 font-medium">Before · {before.points.toFixed(2)}</th>
            <th scope="col" className="pb-1 font-medium">After · {after.points.toFixed(2)}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <tr key={`${row.slot}-${index}`} className="border-t border-[var(--border-subtle)] align-top">
              <th scope="row" className="py-1 text-left font-medium text-[var(--text-muted)]">{row.slot}</th>
              <td className="truncate py-1 pr-2">{cell(row.before, "Leaves the lineup:", "danger")}</td>
              <td className="truncate py-1">{cell(row.after, "Joins the lineup:", "success")}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function WeekCard({ week, teams, playerName }: { week: TradeEvaluationResponse["weeks"][number]; teams: TradeTeamResult[]; playerName: (id: number) => string }) {
  const available = week.projections === "available";
  const teamName = (entry: TeamWeek) => teams.find((team) => team.teamId === entry.teamId)?.name ?? `Team ${entry.teamId}`;
  return (
    <li>
      <details className="group rounded-xl border border-[var(--border-subtle)] bg-[var(--surface-raised)]">
        <summary className={`flex cursor-pointer list-none flex-wrap items-center justify-between gap-x-4 gap-y-1 rounded-xl px-4 py-3 ${FOCUS_RING}`}>
          <span className="flex items-baseline gap-2">
            <span className="text-sm font-semibold">Week {week.week}</span>
            <span className="text-xs text-[var(--text-muted)]">
              {available && week.projectionsCapturedAt ? `Projections from ${formatTime(week.projectionsCapturedAt)}` : "No projections yet"}
            </span>
          </span>
          <span className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
            {week.teams.map((entry) => (
              <span key={entry.teamId} className="flex gap-1.5">
                <span className="max-w-[9rem] truncate text-[var(--text-secondary)]">{teamName(entry)}</span>
                <span className="font-semibold tabular-nums" style={{ color: changeColor(entry.change) }}>{formatChange(entry.change)}</span>
              </span>
            ))}
            <span aria-hidden className="text-[var(--text-muted)] group-open:rotate-180">▾</span>
          </span>
        </summary>
        <div className="border-t border-[var(--border-subtle)] px-4 py-3">
          {available ? (
            <div className="grid gap-4 md:grid-cols-2">
              {week.teams.map((entry) =>
                entry.before && entry.after ? (
                  <Lineup key={entry.teamId} title={teamName(entry)} before={entry.before} after={entry.after} playerName={playerName} />
                ) : null,
              )}
            </div>
          ) : (
            <p className="text-sm text-[var(--text-secondary)]">
              There are no projections for this week yet, so it is left out of the totals.
            </p>
          )}
        </div>
      </details>
    </li>
  );
}

export default function TradeResult({ result, playerName, outdated }: TradeResultProps) {
  const scoring = SCORING_OPTIONS.find((option) => option.value === result.scoring)?.label ?? result.scoring;
  const source = PROJECTION_SOURCES[result.projectionCompany] ?? result.projectionCompany;
  return (
    <section aria-label="Trade evaluation" className={`flex flex-col gap-4 ${outdated ? "opacity-50" : ""}`} aria-live="polite">
      <div className="flex flex-col gap-1 text-sm">
        <p className="text-[var(--text-secondary)]">
          {source} projections, {scoring}
          {result.horizon.status === "ok" && ` · Weeks ${result.horizon.firstWeek}–${result.horizon.lastWeek}`}
          {` · Rosters from ${formatTime(result.rosterCapturedAt)}`}
        </p>
        <p className="text-[var(--text-secondary)]">{deadlineText(result)}</p>
      </div>

      <div className="grid gap-4 md:grid-cols-2">
        {result.teams.map((team) => <TeamCard key={team.teamId} result={result} team={team} playerName={playerName} />)}
      </div>

      {result.horizon.status === "season_over" ? (
        <EmptyState title="The season is over" description="There are no fantasy weeks left to evaluate." />
      ) : (
        <ul className="flex flex-col gap-2" aria-label="Weekly changes">
          {result.weeks.map((week) => <WeekCard key={week.week} week={week} teams={result.teams} playerName={playerName} />)}
        </ul>
      )}
    </section>
  );
}
