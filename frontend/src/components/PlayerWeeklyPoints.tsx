import { useEffect, useMemo, useState } from "react";
import {
  Bar,
  BarChart,
  CartesianGrid,
  Legend,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import DataTable, { type DataTableColumn } from "@/components/design-system/DataTable";
import EmptyState from "@/components/design-system/EmptyState";
import ErrorState from "@/components/design-system/ErrorState";
import {
  playersService,
  type GameLogEntry,
  type PlayerProjections,
} from "@/services/playersService";
import { buildWeeklyPoints, type WeeklyPoints } from "@/utils/player-weekly-points";

const AXIS_TICK_STYLE = { fontSize: 11, fill: "var(--chart-axis-text)" };
const TOOLTIP_CONTENT_STYLE = {
  backgroundColor: "var(--chart-tooltip-bg)",
  borderColor: "var(--chart-tooltip-border)",
  color: "var(--chart-tooltip-text)",
};
const TOOLTIP_TEXT_STYLE = { color: "var(--chart-tooltip-text)" };
const BAR_RADIUS: [number, number, number, number] = [4, 4, 0, 0];

function formatPoints(points: number | null): string {
  return points === null ? "—" : points.toFixed(1);
}

const columns: DataTableColumn<WeeklyPoints>[] = [
  {
    id: "week",
    header: "Week",
    cell: (w) => <span style={{ color: "var(--text-primary)" }}>{w.week}</span>,
  },
  {
    id: "actual",
    header: "Actual",
    align: "right",
    cell: (w) => (
      <span className="font-bold" style={{ color: "var(--text-primary)" }}>
        {formatPoints(w.actual)}
      </span>
    ),
  },
  {
    id: "projected",
    header: "Projected",
    align: "right",
    cell: (w) => (
      <span style={{ color: "var(--text-secondary)" }}>{formatPoints(w.projected)}</span>
    ),
  },
  {
    id: "capturedAt",
    header: "Projection updated",
    align: "right",
    cell: (w) => (
      <span style={{ color: "var(--text-muted)" }}>
        {w.capturedAt && w.projected !== null
          ? new Date(w.capturedAt).toLocaleString(undefined, {
              month: "short",
              day: "numeric",
              hour: "numeric",
              minute: "2-digit",
            })
          : "—"}
      </span>
    ),
  },
];

interface PlayerWeeklyPointsProps {
  playerId: string;
  gameLog: GameLogEntry[];
}

/** A season's weekly scores, then the latest projection for each remaining week. */
export default function PlayerWeeklyPoints({ playerId, gameLog }: PlayerWeeklyPointsProps) {
  const [projections, setProjections] = useState<PlayerProjections | null>(null);
  const [isLoading, setIsLoading] = useState(true);
  const [error, setError] = useState<Error | null>(null);

  useEffect(() => {
    let cancelled = false;

    async function fetchProjections() {
      try {
        setIsLoading(true);
        setError(null);
        setProjections(null);
        const data = await playersService.getPlayerProjections(playerId);
        if (!cancelled) setProjections(data);
      } catch (err) {
        if (!cancelled) {
          setError(err instanceof Error ? err : new Error("Failed to load projections"));
        }
      } finally {
        if (!cancelled) setIsLoading(false);
      }
    }

    fetchProjections();
    return () => {
      cancelled = true;
    };
  }, [playerId]);

  const { season, weeks } = useMemo(
    () => buildWeeklyPoints(gameLog, projections),
    [gameLog, projections]
  );
  const hasPoints = weeks.some((w) => w.actual !== null || w.projected !== null);
  const hasProjections = weeks.some((w) => w.projected !== null);

  return (
    <Card>
      <CardContent className="p-6">
        <h2 className="text-xl font-semibold" style={{ color: "var(--text-primary)" }}>
          {season && !isLoading ? `${season} Weekly Points` : "Weekly Points"}
        </h2>
        <p className="text-sm mt-1" style={{ color: "var(--text-muted)" }}>
          Actual points use ESPN league scoring, averaged if the player was in more than one
          league. Projections are the latest from Sleeper in full PPR.
        </p>
        <div className="mt-4 space-y-4">
          {isLoading ? (
            <Skeleton className="h-[300px] w-full" />
          ) : (
            <>
              {error && <ErrorState message={`Failed to load projections: ${error.message}`} />}
              {hasPoints ? (
                <>
                  <ResponsiveContainer width="100%" height={300}>
                    <BarChart data={weeks} margin={{ top: 5, right: 20, left: 0, bottom: 5 }}>
                      <CartesianGrid vertical={false} stroke="var(--chart-grid)" opacity={0.5} />
                      <XAxis
                        dataKey="week"
                        tick={AXIS_TICK_STYLE}
                        tickFormatter={(week) => `Wk ${week}`}
                      />
                      <YAxis tick={AXIS_TICK_STYLE} width={40} />
                      <Tooltip
                        cursor={{ fill: "var(--chart-grid)", opacity: 0.3 }}
                        contentStyle={TOOLTIP_CONTENT_STYLE}
                        labelStyle={TOOLTIP_TEXT_STYLE}
                        itemStyle={TOOLTIP_TEXT_STYLE}
                        labelFormatter={(week) => `Week ${week}`}
                        formatter={(value) => Number(value).toFixed(1)}
                      />
                      <Legend
                        formatter={(name) => (
                          <span style={{ color: "var(--chart-legend-text)" }}>{name}</span>
                        )}
                      />
                      {/* A week has one or the other, so a shared stack centers each bar. */}
                      <Bar
                        dataKey="actual"
                        name="Actual"
                        stackId="points"
                        fill="var(--chart-series-1)"
                        maxBarSize={24}
                        radius={BAR_RADIUS}
                      />
                      <Bar
                        dataKey="projected"
                        name="Projected"
                        stackId="points"
                        fill="var(--chart-series-2)"
                        maxBarSize={24}
                        radius={BAR_RADIUS}
                      />
                    </BarChart>
                  </ResponsiveContainer>
                  {!error && !hasProjections && (
                    <p className="text-sm" style={{ color: "var(--text-muted)" }}>
                      No upcoming projections are available for this player.
                    </p>
                  )}
                  <DataTable columns={columns} rows={weeks} rowKey={(w) => String(w.week)} />
                </>
              ) : (
                !error && (
                  <EmptyState title="No weekly scores or projections are available for this player." />
                )
              )}
            </>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
