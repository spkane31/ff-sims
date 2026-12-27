import { useCallback, useState } from "react";
import { useRouter } from "next/router";
import { useSchedule } from "@/hooks/useSchedule";
import { useStrengthOfSchedule, TeamStrength } from "@/hooks/useStrengthOfSchedule";
import { Matchup } from "@/types/models";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@/components/ui/select";
import ErrorState from "@/components/design-system/ErrorState";
import EmptyState from "@/components/design-system/EmptyState";
import ScheduleWeekBlock from "@/components/ScheduleWeekBlock";
import {
  computeSeasonRecords,
  groupScheduleByWeek,
} from "@/utils/schedule-weeks";
import { useAsyncQuery } from "@/hooks/useAsyncQuery";
import {
  teamProjectionsService,
  type TeamProjectionsResponse,
} from "@/services/teamProjectionsService";
import { matchupProjection } from "@/utils/matchup-projections";

const SCORING_LABELS: Record<string, string> = { ppr: "PPR", half_ppr: "Half-PPR", std: "Standard" };

function formatCapture(value: string) {
  return new Date(value).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

export default function Schedule() {
  const router = useRouter();
  const leagueId = Number(router.query.leagueId);
  const [selectedYear, setSelectedYear] = useState<string>("");
  const [selectedTeam, setSelectedTeam] = useState<string>("all");
  const { schedule, isLoading, error } = useSchedule(leagueId, {
    gameType: "all",
  });
  // Best-lineup projections for upcoming matchups. Without them (no roster
  // snapshot, or the weeks have started) a game keeps ESPN's projection.
  const loadProjections = useCallback(
    () => teamProjectionsService.get(leagueId).catch(() => null),
    [leagueId]
  );
  const { data: projections } = useAsyncQuery<TeamProjectionsResponse | null>(loadProjections, {
    initialData: null,
    enabled: Number.isInteger(leagueId) && leagueId > 0,
    errorMessage: "Team projections could not be loaded.",
  });

  // Server-side filtering now handles playoff detection

  // Transform API data - server now handles filtering
  const scheduleData: Matchup[] =
    !isLoading && schedule
      ? schedule.data.matchups.flat().map((game) => ({
          leagueId: 1, // TODO: this might not be necessary
          id: game.id,
          createdAt: "2023-10-01T00:00:00Z",
          updatedAt: "2023-10-01T00:00:00Z",
          season: game.year,
          year: game.year,
          week: game.week,
          homeTeamId: game.homeTeamId || 0,
          awayTeamId: game.awayTeamId || 0,
          homeTeamESPNID: game.homeTeamESPNID || 0,
          awayTeamESPNID: game.awayTeamESPNID || 0,
          homeTeamName: game.homeTeamName,
          awayTeamName: game.awayTeamName,
          homeScore: game.homeScore,
          awayScore: game.awayScore,
          homeProjectedScore: game.homeProjectedScore,
          awayProjectedScore: game.awayProjectedScore,
          completed: game.completed,
          homeTeam: game.homeTeam,
          awayTeam: game.awayTeam,
          gameType: game.gameType,
          playoffGameType: game.playoffGameType,
          isPlayoff: game.isPlayoff || false,
        }))
      : [];

  const years: number[] = Array.from(
    new Set(scheduleData.map((game) => game.year))
  ).sort((a, b) => b - a);

  // Default to the latest season once data arrives, like ESPN does.
  const activeYear =
    selectedYear !== "" ? Number(selectedYear) : years[0] ?? undefined;

  const seasonTeams = Array.from(
    new Map(
      scheduleData
        .filter((g) => g.year === activeYear)
        .flatMap((g) => [
          [g.homeTeamESPNID, g.homeTeamName] as const,
          [g.awayTeamESPNID, g.awayTeamName] as const,
        ])
    ).entries()
  ).sort(([, a], [, b]) => a.localeCompare(b));

  const records =
    activeYear !== undefined
      ? computeSeasonRecords(scheduleData, activeYear)
      : new Map();
  const weekBlocks =
    activeYear !== undefined
      ? groupScheduleByWeek(
          scheduleData,
          activeYear,
          selectedTeam === "all" ? null : Number(selectedTeam)
        )
      : [];

  const lastMatchupWeek = Math.max(
    0,
    ...scheduleData.filter((g) => g.year === activeYear).map((g) => g.week)
  );
  const projectionFor = (game: Matchup) =>
    matchupProjection(game, lastMatchupWeek, projections);
  const showsProjections = weekBlocks.some((block) =>
    block.games.some((game) => projectionFor(game) !== null)
  );

  const targetYear = activeYear;

  const { overallStrength, remainingStrength } = useStrengthOfSchedule(scheduleData, targetYear);

  // Helper function to get color based on difficulty
  const getDifficultyColor = (
    difficulty: TeamStrength["difficulty"]
  ): string => {
    switch (difficulty) {
      case "Hard":
        return "var(--status-danger-fg)";
      case "Med":
        return "var(--status-warning-fg)";
      case "Easy":
        return "var(--status-success-fg)";
      default:
        return "var(--text-muted)";
    }
  };

  return (
    <div className="space-y-8">
      <section>
        <h1
          className="text-3xl md:text-4xl font-bold mb-6"
          style={{ color: "var(--text-primary)" }}
        >
          League Schedule
        </h1>
        <p
          className="text-lg mb-8 max-w-3xl"
          style={{ color: "var(--text-muted)" }}
        >
          View upcoming matchups and past results for all teams in your
          league.
        </p>

        <Card className="mb-8">
          <CardContent className="p-6">
            <h2
              className="text-xl font-semibold mb-4"
              style={{ color: "var(--text-primary)" }}
            >
              Strength of Schedule
            </h2>
            {isLoading ? (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
                <div className="space-y-3">
                  <Skeleton className="h-4 w-32" />
                  <Skeleton className="h-5 w-full" />
                  <Skeleton className="h-5 w-full" />
                  <Skeleton className="h-5 w-full" />
                </div>
                <div className="space-y-3">
                  <Skeleton className="h-4 w-32" />
                  <Skeleton className="h-5 w-full" />
                  <Skeleton className="h-5 w-full" />
                  <Skeleton className="h-5 w-full" />
                </div>
              </div>
            ) : overallStrength.length === 0 ? (
              <EmptyState title="No strength of schedule data available for the selected year. Make sure future matchups are loaded." />
            ) : (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
                <div>
                  <h3 className="text-lg font-medium mb-3">Remaining</h3>
                  <div
                    className="flex items-center mb-2 text-xs font-medium"
                    style={{ color: "var(--text-muted)" }}
                  >
                    <span className="w-40">Team</span>
                    <span className="flex-1 ml-3">Schedule Difficulty</span>
                    <span className="w-20 text-right ml-3">Opp Win %</span>
                  </div>
                  <div className="space-y-3">
                    {remainingStrength.map(
                      ({ team, difficulty, strengthPercentage }) => (
                        <div key={team} className="flex items-center">
                          <span className="w-40 text-sm truncate">{team}</span>
                          <div
                            className="flex-1 h-5 rounded-full overflow-hidden ml-3"
                            style={{ backgroundColor: "var(--surface-sunken)" }}
                          >
                            <div
                              className="h-full"
                              style={{
                                width: `${strengthPercentage}%`,
                                backgroundColor: getDifficultyColor(difficulty),
                              }}
                            ></div>
                          </div>
                          <span className="w-20 text-right text-sm ml-3">
                            {strengthPercentage}%
                          </span>
                        </div>
                      )
                    )}
                  </div>
                </div>

                <div>
                  <h3 className="text-lg font-medium mb-3">Season Overall</h3>
                  <div
                    className="flex items-center mb-2 text-xs font-medium"
                    style={{ color: "var(--text-muted)" }}
                  >
                    <span className="w-40">Team</span>
                    <span className="flex-1 ml-3">Schedule Difficulty</span>
                    <span className="w-20 text-right ml-3">Opp Win %</span>
                  </div>
                  <div className="space-y-3">
                    {overallStrength.map(
                      ({ team, difficulty, strengthPercentage }) => (
                        <div key={team} className="flex items-center">
                          <span className="w-40 text-sm truncate">{team}</span>
                          <div
                            className="flex-1 h-5 rounded-full overflow-hidden ml-3"
                            style={{ backgroundColor: "var(--surface-sunken)" }}
                          >
                            <div
                              className="h-full"
                              style={{
                                width: `${strengthPercentage}%`,
                                backgroundColor: getDifficultyColor(difficulty),
                              }}
                            ></div>
                          </div>
                          <span className="w-20 text-right text-sm ml-3">
                            {strengthPercentage}%
                          </span>
                        </div>
                      )
                    )}
                  </div>
                </div>
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardContent className="p-6">
            <div className="flex flex-wrap items-end gap-4 mb-6">
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="yearFilter"
                  className="text-xs font-medium"
                  style={{ color: "var(--text-muted)" }}
                >
                  Season
                </label>
                <Select
                  value={activeYear !== undefined ? String(activeYear) : ""}
                  onValueChange={(v) => {
                    setSelectedYear(v);
                    setSelectedTeam("all");
                  }}
                  disabled={isLoading}
                >
                  <SelectTrigger id="yearFilter" aria-label="Season" className="w-32">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {years.map((year) => (
                      <SelectItem key={year} value={String(year)}>
                        {year}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="teamFilter"
                  className="text-xs font-medium"
                  style={{ color: "var(--text-muted)" }}
                >
                  Team Schedule
                </label>
                <Select
                  value={selectedTeam}
                  onValueChange={(v) => setSelectedTeam(v)}
                  disabled={isLoading}
                >
                  <SelectTrigger id="teamFilter" aria-label="Team Schedule" className="w-56">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="all">All</SelectItem>
                    {seasonTeams.map(([id, name]) => (
                      <SelectItem key={id} value={String(id)}>
                        {name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            {isLoading ? (
              <div className="space-y-2">
                <Skeleton className="h-10 w-full" />
                <Skeleton className="h-10 w-full" />
                <Skeleton className="h-10 w-full" />
                <Skeleton className="h-10 w-full" />
                <Skeleton className="h-10 w-full" />
              </div>
            ) : error ? (
              <ErrorState message={error.message} />
            ) : weekBlocks.length === 0 ? (
              <EmptyState title="No matchups for this season." />
            ) : (
              <div className="space-y-8">
                {showsProjections && projections && (
                  <p className="text-sm" style={{ color: "var(--text-muted)" }}>
                    Upcoming scores are each team&apos;s projected best lineup on{" "}
                    {projections.projectionCompany === "rotowire" ? "RotoWire" : projections.projectionCompany}{" "}
                    projections ({SCORING_LABELS[projections.scoring] ?? projections.scoring}), rosters from{" "}
                    {formatCapture(projections.rosterCapturedAt)}.
                  </p>
                )}
                {weekBlocks.map((block) => (
                  <ScheduleWeekBlock
                    key={block.week}
                    leagueId={leagueId}
                    label={block.label}
                    games={block.games}
                    records={records}
                    projectionFor={projectionFor}
                    highlightTeamId={
                      selectedTeam === "all" ? null : Number(selectedTeam)
                    }
                  />
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </section>
    </div>
  );
}
