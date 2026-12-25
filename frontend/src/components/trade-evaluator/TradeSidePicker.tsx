import { Button } from "@/components/ui/button";
import { FOCUS_RING } from "@/components/design-system/focus-ring";
import type { RosterSnapshotPlayer, RosterSnapshotTeam } from "@/services/tradeEvaluatorService";
import { slotGroup, type SlotGroup, type Side, type TradeProblem } from "@/utils/trade-evaluator";

// Lineup order for starters; unknown slots sort last, keeping roster order.
const SLOT_ORDER = ["QB", "OP", "RB", "WR", "TE", "FLEX", "D/ST", "K"];

function slotRank(slot: string) {
  const index = SLOT_ORDER.indexOf(slot);
  return index === -1 ? SLOT_ORDER.length : index;
}

const GROUPS: { label: string; group: SlotGroup }[] = [
  { label: "Starters", group: "starter" },
  { label: "Bench", group: "bench" },
  { label: "IR", group: "ir" },
  { label: "Reserve", group: "reserve" },
];

export function problemMessage(problem: TradeProblem): string {
  switch (problem.kind) {
    case "same_team":
      return "Both sides are the same team. Pick a different team for one side.";
    case "unknown_team":
      return `Team ${problem.id} isn't in this league's current rosters.`;
    case "sends_without_team":
      return "Players are listed for this side, but no team is picked.";
    case "bad_id":
      return `"${problem.id}" isn't a player ID.`;
    case "not_on_team":
      return `Player ${problem.id} isn't on this team's current roster.`;
    case "bad_scoring":
      return `"${problem.value}" isn't a scoring option. Pick PPR, Half-PPR or Standard.`;
  }
}

interface TradeSidePickerProps {
  side: Side;
  label: string;
  teams: RosterSnapshotTeam[];
  teamId?: string;
  otherTeamId?: string;
  sends: string[];
  problems: TradeProblem[];
  onTeamChange: (teamId: string | undefined) => void;
  onToggle: (playerId: string) => void;
  onRemoveProblem: (problem: TradeProblem) => void;
}

function PlayerRow({ player, checked, onToggle }: {
  player: RosterSnapshotPlayer;
  checked: boolean;
  onToggle: () => void;
}) {
  const selectable = player.selectable && player.playerId !== null;
  return (
    <li>
      <label
        className={`flex min-h-11 items-center gap-3 rounded-md px-2 py-1.5 text-sm ${
          selectable ? "cursor-pointer hover:bg-[var(--surface-sunken)]" : "cursor-not-allowed opacity-60"
        }`}
      >
        <input
          type="checkbox"
          className={`size-4 shrink-0 accent-[var(--action-primary)] ${FOCUS_RING}`}
          checked={checked}
          disabled={!selectable}
          onChange={onToggle}
        />
        <span className="w-10 shrink-0 text-xs font-medium text-[var(--text-muted)]">{player.slot}</span>
        <span className="min-w-0 flex-1">
          <span className="block truncate font-medium">{selectable ? player.name : `ESPN player ${player.espnId}`}</span>
          <span className="block text-xs text-[var(--text-muted)]">
            {selectable ? [player.position, player.nflTeam].filter(Boolean).join(" · ") : "Not in the player database, so it can't be traded"}
          </span>
        </span>
      </label>
    </li>
  );
}

export default function TradeSidePicker({
  side, label, teams, teamId, otherTeamId, sends, problems, onTeamChange, onToggle, onRemoveProblem,
}: TradeSidePickerProps) {
  const team = teams.find((entry) => String(entry.teamId) === teamId);
  const knownTeam = Boolean(team) || !teamId;
  const selected = new Set(sends);
  const sideProblems = problems.filter((problem) => "side" in problem && problem.side === side);
  const selectId = `trade-team-${side}`;

  return (
    <section
      className="flex min-w-0 flex-col gap-3 rounded-xl border border-[var(--border-subtle)] bg-[var(--surface-raised)] p-4"
      aria-labelledby={`${selectId}-label`}
    >
      <div className="flex flex-col gap-1">
        <label id={`${selectId}-label`} htmlFor={selectId} className="text-xs font-medium text-[var(--text-secondary)]">
          {label}
        </label>
        <select
          id={selectId}
          className={`min-h-11 w-full min-w-0 rounded-md border border-[var(--border-strong)] bg-[var(--surface-raised)] px-3 text-sm text-[var(--text-primary)] ${FOCUS_RING}`}
          value={teamId ?? ""}
          onChange={(event) => onTeamChange(event.target.value || undefined)}
        >
          <option value="">Pick a team</option>
          {!knownTeam && <option value={teamId}>Unknown team ({teamId})</option>}
          {teams.map((entry) => (
            <option key={entry.teamId} value={entry.teamId} disabled={String(entry.teamId) === otherTeamId}>
              {entry.name}
            </option>
          ))}
        </select>
      </div>

      {sideProblems.length > 0 && (
        <ul className="flex flex-col gap-2" aria-label={`${label} problems`}>
          {sideProblems.map((problem) => (
            <li
              key={JSON.stringify(problem)}
              role="alert"
              className="flex items-center justify-between gap-3 rounded-md border px-3 py-2 text-sm"
              style={{ borderColor: "var(--status-danger-fg)", backgroundColor: "var(--status-danger-bg)", color: "var(--status-danger-fg)" }}
            >
              <span className="min-w-0 [overflow-wrap:anywhere]">{problemMessage(problem)}</span>
              <Button type="button" size="sm" variant="outline" onClick={() => onRemoveProblem(problem)}>
                Remove
              </Button>
            </li>
          ))}
        </ul>
      )}

      {team && (
        <div className="flex flex-col gap-3">
          <p className="text-xs text-[var(--text-secondary)]" aria-live="polite">
            {selected.size === 0 ? "Pick the players this team sends." : `Sends ${selected.size} ${selected.size === 1 ? "player" : "players"}.`}
          </p>
          {GROUPS.map((group) => {
            const players = team.players
              .filter((player) => slotGroup(player.slot) === group.group)
              .sort((x, y) => slotRank(x.slot) - slotRank(y.slot));
            if (players.length === 0) return null;
            return (
              <fieldset key={group.label} className="flex flex-col gap-1">
                <legend className="mb-1 text-xs font-semibold uppercase tracking-wide text-[var(--text-muted)]">{group.label}</legend>
                <ul className="flex flex-col">
                  {players.map((player) => (
                    <PlayerRow
                      key={player.espnId}
                      player={player}
                      checked={player.playerId !== null && selected.has(String(player.playerId))}
                      onToggle={() => player.playerId !== null && onToggle(String(player.playerId))}
                    />
                  ))}
                </ul>
              </fieldset>
            );
          })}
        </div>
      )}
    </section>
  );
}
