import Head from "next/head";
import { useRouter } from "next/router";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import EmptyState from "@/components/design-system/EmptyState";
import ErrorState from "@/components/design-system/ErrorState";
import TradeResult, { formatTime } from "@/components/trade-evaluator/TradeResult";
import TradeSidePicker, { problemMessage } from "@/components/trade-evaluator/TradeSidePicker";
import { useAsyncQuery } from "@/hooks/useAsyncQuery";
import { ApiError } from "@/services/apiClient";
import {
  tradeEvaluatorService,
  type RosterSnapshotResponse,
  type Scoring,
  type TradeEvaluationResponse,
} from "@/services/tradeEvaluatorService";
import {
  SCORING_OPTIONS,
  createRequestTracker,
  evaluationProblem,
  isActiveScoring,
  parseTradeQuery,
  queuedRerun,
  resultView,
  scoringChangeAction,
  tradeKey,
  tradeQuery,
  tradeRequest,
  validateTrade,
  type EvaluationProblem,
  type Side,
  type TradeProblem,
  type TradeState,
} from "@/utils/trade-evaluator";

function positiveID(value: string | string[] | undefined) {
  if (typeof value !== "string" || !/^\d+$/.test(value)) return undefined;
  const number = Number(value);
  return Number.isSafeInteger(number) && number > 0 ? number : undefined;
}

type Evaluation =
  | { status: "idle" }
  | { status: "pending"; key: string }
  | { status: "done"; key: string; result: TradeEvaluationResponse }
  | { status: "error"; key: string; problem: EvaluationProblem };

function sendsOf(state: TradeState, side: Side) {
  return side === "a" ? state.sendA : state.sendB;
}

function withSends(state: TradeState, side: Side, sends: string[]): TradeState {
  return side === "a" ? { ...state, sendA: sends } : { ...state, sendB: sends };
}

function TradeEvaluator({ leagueId, state, onChange }: {
  leagueId: number;
  state: TradeState;
  onChange: (next: TradeState) => void;
}) {
  const loadRoster = useCallback(() => tradeEvaluatorService.getRosterSnapshot(leagueId), [leagueId]);
  const roster = useAsyncQuery<RosterSnapshotResponse | null>(loadRoster, {
    initialData: null,
    errorMessage: "The league's rosters could not be loaded.",
  });
  const [evaluation, setEvaluation] = useState<Evaluation>({ status: "idle" });
  const tracker = useRef(createRequestTracker());
  const currentKey = tradeKey(state);
  const keyRef = useRef(currentKey);
  useEffect(() => { keyRef.current = currentKey; }, [currentKey]);

  const snapshot = roster.data;
  const snapshotRef = useRef(snapshot);
  useEffect(() => { snapshotRef.current = snapshot; }, [snapshot]);
  // A roster reload is in flight. Evaluating now would check the trade against
  // the roster that is being replaced, so evaluation waits for it.
  const refreshing = roster.isLoading && snapshot !== null;
  const problems = useMemo(() => (snapshot ? validateTrade(state, snapshot) : []), [snapshot, state]);
  const built = snapshot ? tradeRequest(state, snapshot) : { reason: "Rosters are loading." };
  // Only a request for the trade on screen blocks another one. A request for
  // an older trade is left to finish and its response is discarded.
  const pending = evaluation.status === "pending" && evaluation.key === currentKey;
  const refetchRoster = roster.refetch;

  const evaluate = useCallback(async (target: TradeState) => {
    if (!snapshot || refreshing) return;
    const next = tradeRequest(target, snapshot);
    if (!("request" in next)) return;
    const key = tradeKey(target);
    keyRef.current = key;
    const token = tracker.current.start(key);
    setEvaluation({ status: "pending", key });
    try {
      const result = await tradeEvaluatorService.evaluate(leagueId, next.request);
      if (!tracker.current.accepts(token, keyRef.current)) {
        if (tracker.current.isLatest(token)) setEvaluation({ status: "idle" });
        return;
      }
      setEvaluation({ status: "done", key, result });
      // The API read a newer snapshot than the page has: load it. The result
      // is shown only once the roster on screen matches it (resultView).
      const live = snapshotRef.current;
      if (live && Date.parse(result.rosterCapturedAt) > Date.parse(live.capturedAt)) void refetchRoster();
    } catch (error) {
      if (!tracker.current.accepts(token, keyRef.current)) {
        if (tracker.current.isLatest(token)) setEvaluation({ status: "idle" });
        return;
      }
      const problem = evaluationProblem(error);
      setEvaluation({ status: "error", key, problem });
      if (problem.reloadRoster) void refetchRoster();
    }
  }, [leagueId, refetchRoster, refreshing, snapshot]);

  function update(next: TradeState) {
    keyRef.current = tradeKey(next);
    onChange(next);
  }

  // A scoring change made during a roster refresh, waiting to re-run.
  const queuedKey = useRef<string | null>(null);
  useEffect(() => {
    const action = queuedRerun(queuedKey.current, currentKey, refreshing);
    if (action === "run" || action === "drop") queuedKey.current = null;
    if (action === "run") void evaluate(state);
  }, [currentKey, evaluate, refreshing, state]);

  function changeScoring(scoring: Scoring) {
    if (isActiveScoring(state, scoring)) return;
    const next = { ...state, scoring };
    update(next);
    const action = scoringChangeAction({
      shownKey: evaluation.status === "done" ? evaluation.key : null,
      pendingKey: evaluation.status === "pending" ? evaluation.key : null,
      queuedKey: queuedKey.current,
      currentKey,
      refreshing,
    });
    if (action === "rerun") void evaluate(next);
    if (action === "queue") queuedKey.current = tradeKey(next);
  }

  function removeProblem(problem: TradeProblem) {
    if (problem.kind === "same_team") return;
    if (problem.kind === "bad_scoring") return update({ ...state, scoring: undefined });
    if (problem.kind === "unknown_team") {
      return update(problem.side === "a" ? { ...state, teamA: undefined, sendA: [] } : { ...state, teamB: undefined, sendB: [] });
    }
    if (problem.kind === "sends_without_team") return update(withSends(state, problem.side, []));
    update(withSends(state, problem.side, sendsOf(state, problem.side).filter((id) => id !== problem.id)));
  }

  if (roster.isLoading && !snapshot) {
    return (
      <div className="space-y-3" role="status" aria-label="Loading rosters">
        <Skeleton className="h-10 w-56" />
        <div className="grid gap-4 md:grid-cols-2">
          <Skeleton className="h-72 w-full" />
          <Skeleton className="h-72 w-full" />
        </div>
      </div>
    );
  }
  if (roster.error instanceof ApiError && roster.error.status === 404) {
    return (
      <EmptyState
        title="No roster snapshot for this league yet"
        description="Trades can be evaluated once ESPN rosters for this league have been captured. Rosters are captured daily."
      />
    );
  }
  if (roster.error || !snapshot) {
    return <ErrorState message="The league's rosters could not be loaded." onRetry={() => void roster.refetch()} />;
  }

  const shown = evaluation.status === "done" ? evaluation : null;
  const view = shown ? resultView(shown, snapshot, problems, currentKey) : null;
  const globalProblems = problems.filter((problem) => !("side" in problem));
  const canEvaluate = !pending && !refreshing && "request" in built;
  const blockedReason = refreshing ? "Rosters are reloading." : "reason" in built ? built.reason : null;

  return (
    <div className="flex flex-col gap-5">
      <p className="text-sm text-[var(--text-secondary)]">
        {snapshot.season} rosters from {formatTime(snapshot.capturedAt)}. Pick each team and the players it sends, then evaluate the
        trade against each team&apos;s best weekly lineup.
      </p>

      <div className="grid gap-4 md:grid-cols-2">
        {(["a", "b"] as const).map((side) => (
          <TradeSidePicker
            key={side}
            side={side}
            label={side === "a" ? "Team 1" : "Team 2"}
            teams={snapshot.teams}
            teamId={side === "a" ? state.teamA : state.teamB}
            otherTeamId={side === "a" ? state.teamB : state.teamA}
            sends={sendsOf(state, side)}
            problems={problems}
            onTeamChange={(teamId) => update(side === "a" ? { ...state, teamA: teamId, sendA: [] } : { ...state, teamB: teamId, sendB: [] })}
            onToggle={(playerId) => {
              const sends = sendsOf(state, side);
              update(withSends(state, side, sends.includes(playerId) ? sends.filter((id) => id !== playerId) : [...sends, playerId]));
            }}
            onRemoveProblem={removeProblem}
          />
        ))}
      </div>

      {globalProblems.length > 0 && (
        <ul className="flex flex-col gap-2">
          {globalProblems.map((problem) => (
            <li key={problem.kind} role="alert" className="text-sm font-medium text-[var(--status-danger-fg)] [overflow-wrap:anywhere]">
              {problemMessage(problem)}
            </li>
          ))}
        </ul>
      )}

      <div className="flex flex-wrap items-end gap-4">
        <div className="flex flex-col gap-1" role="group" aria-label="Scoring">
          <span className="text-xs font-medium text-[var(--text-secondary)]">Scoring</span>
          <div className="flex gap-2">
            {SCORING_OPTIONS.map((option) => {
              const active = isActiveScoring(state, option.value);
              return (
                <Button
                  key={option.value}
                  type="button"
                  size="lg"
                  variant={active ? "default" : "outline"}
                  aria-pressed={active}
                  onClick={() => changeScoring(option.value)}
                >
                  {option.label}
                </Button>
              );
            })}
          </div>
        </div>
        <div className="flex flex-col gap-1">
          <Button type="button" size="lg" disabled={!canEvaluate} onClick={() => void evaluate(state)}>
            {pending ? "Evaluating…" : "Evaluate trade"}
          </Button>
        </div>
        {!pending && blockedReason && <p className="pb-2 text-sm text-[var(--text-secondary)]">{blockedReason}</p>}
      </div>

      {pending && (
        <div className="space-y-3" role="status" aria-label="Evaluating trade">
          <Skeleton className="h-28 w-full" />
          <Skeleton className="h-14 w-full" />
        </div>
      )}
      {evaluation.status === "error" && evaluation.key === currentKey && (
        <ErrorState
          message={evaluation.problem.message}
          onRetry={evaluation.problem.retry && !refreshing ? () => void evaluate(state) : undefined}
        />
      )}
      {view?.kind === "roster_changed" && (
        <ErrorState
          message={`Rosters updated at ${formatTime(view.rosterCapturedAt)}. Check the trade and evaluate again.`}
          onRetry={canEvaluate ? () => void evaluate(state) : undefined}
        />
      )}
      {!pending && shown && view && view.kind !== "roster_changed" && (
        <>
          {view.kind === "outdated" && (
            <p role="status" className="text-sm font-medium text-[var(--status-warning-fg)]">
              Trade changed. Evaluate again to update these results.
            </p>
          )}
          <TradeResult
            result={shown.result}
            outdated={view.kind === "outdated"}
            playerName={(id) => snapshot.teams.flatMap((team) => team.players).find((player) => player.playerId === id)?.name ?? `Player ${id}`}
          />
        </>
      )}
    </div>
  );
}

export default function TradeEvaluatorPage() {
  const router = useRouter();
  const leagueId = positiveID(router.query.leagueId);
  const state = useMemo(() => parseTradeQuery(router.query), [router.query]);

  function onChange(next: TradeState) {
    void router.push(
      { pathname: router.pathname, query: { leagueId: String(leagueId), ...tradeQuery(next) } },
      undefined,
      { shallow: true, scroll: false },
    );
  }

  return (
    <div className="space-y-4 sm:space-y-5">
      <Head><title>Trade Evaluator | FF Sims</title></Head>
      <header className="space-y-1 border-b border-[var(--border-subtle)] pb-4">
        <h1 className="text-3xl font-bold tracking-tight sm:text-4xl">Trade Evaluator</h1>
        <p className="text-sm text-[var(--text-secondary)]">
          See how a trade changes each team&apos;s projected starting lineup for the rest of the season.
        </p>
      </header>
      {!router.isReady ? (
        <Skeleton className="h-72 w-full" />
      ) : leagueId ? (
        <TradeEvaluator key={leagueId} leagueId={leagueId} state={state} onChange={onChange} />
      ) : (
        <EmptyState title="League not found" description="Open the trade evaluator from a league's menu." />
      )}
    </div>
  );
}
