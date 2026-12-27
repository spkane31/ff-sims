import { useEffect, useState } from "react";
import { useRouter } from "next/router";
import Head from "next/head";
import { useTransactions } from "@/hooks/useTransactions";
import { useLeagueYears } from "@/hooks/useLeagues";
import type { Transaction } from "@/services/transactionsService";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@/components/ui/select";
import { Tabs, TabsList, TabsTrigger, TabsContent } from "@/components/ui/tabs";
import EmptyState from "@/components/design-system/EmptyState";
import ErrorState from "@/components/design-system/ErrorState";
import DataTable, { type DataTableColumn } from "@/components/design-system/DataTable";
import DraftRewindView from "@/components/draft/DraftRewindView";

const LIMIT = 25;

type Tab = "draft-rewind" | "transactions";

function txTypeLabel(type: string): string {
  switch (type) {
    case "trade": return "Trade";
    case "waiver": return "Waiver";
    case "draft": return "Draft";
    default: return type;
  }
}

// Colorblind-safe qualitative palette (--chart-series-*) — transaction type is
// an unordered category (trade vs. waiver vs. everything else), not a status,
// so the semantic --status-* tokens don't apply here.
function txTypeColor(type: string): string {
  switch (type) {
    case "trade": return "var(--chart-series-1)";
    case "waiver": return "var(--chart-series-2)";
    default: return "var(--chart-series-6)";
  }
}

export default function Transactions() {
  const router = useRouter();
  const leagueId = Number(router.query.leagueId);
  const tab: Tab = router.query.tab === "transactions" ? "transactions" : "draft-rewind";
  const [selectedYear, setSelectedYear] = useState<number>(2024);
  const [page, setPage] = useState(1);
  const [hasInitialized, setHasInitialized] = useState(false);

  const { years: availableYears, isLoading: yearsLoading } = useLeagueYears(leagueId);

  const {
    transactions,
    total: txTotal,
    totalPages: txTotalPages,
    isLoading: txLoading,
    error: txError,
  } = useTransactions(leagueId, page, LIMIT, tab === "transactions" ? selectedYear : undefined);

  useEffect(() => {
    if (!router.isReady) return;
    if (availableYears && availableYears.length > 0 && !hasInitialized) {
      const urlYear = parseInt(router.query.year as string);
      setSelectedYear(urlYear > 0 ? urlYear : availableYears[0]);
      const urlPage = parseInt(router.query.page as string);
      if (urlPage > 0) setPage(urlPage);
      setHasInitialized(true);
    }
  }, [router.isReady, router.query, availableYears, hasInitialized]);

  function changeTab(next: Tab) {
    // Draft Rewind changes the season through the URL, so pick it up here.
    const urlYear = parseInt(router.query.year as string);
    if (urlYear > 0) setSelectedYear(urlYear);
    setPage(1);
    router.push(
      { pathname: router.pathname, query: { ...router.query, tab: next, page: "1" } },
      undefined,
      { shallow: true }
    );
  }

  function changeYear(year: number) {
    setSelectedYear(year);
    setPage(1);
    router.push(
      { pathname: router.pathname, query: { ...router.query, year: String(year), page: "1" } },
      undefined,
      { shallow: true }
    );
  }

  function goToPage(p: number) {
    setPage(p);
    router.push(
      { pathname: router.pathname, query: { ...router.query, page: String(p) } },
      undefined,
      { shallow: true }
    );
  }

  const transactionColumns: DataTableColumn<Transaction>[] = [
    {
      id: "date",
      header: "Date",
      cell: (tx) => <span style={{ color: "var(--text-secondary)" }}>{tx.date}</span>,
    },
    {
      id: "type",
      header: "Type",
      cell: (tx) => (
        <Badge
          variant="outline"
          style={{ color: txTypeColor(tx.type), borderColor: txTypeColor(tx.type) }}
        >
          {txTypeLabel(tx.type)}
        </Badge>
      ),
    },
    {
      id: "team",
      header: "Team",
      cell: (tx) => <span style={{ color: "var(--text-primary)" }}>{tx.teams?.[0] ?? "—"}</span>,
    },
    {
      id: "players",
      header: "Players",
      cell: (tx) => (
        <span style={{ color: "var(--text-secondary)" }}>
          {tx.players?.map((p) => p.name).join(", ") || "—"}
        </span>
      ),
    },
  ];

  return (
    <div className="space-y-8">
      <Head><title>{tab === "transactions" ? "Transactions" : "Draft Rewind"} | FF Sims</title></Head>
      <section>
        <h1 className="text-3xl md:text-4xl font-bold mb-6" style={{ color: "var(--text-primary)" }}>
          Transactions
        </h1>

        <Tabs value={tab} onValueChange={(v) => changeTab(v as Tab)}>
          <TabsList variant="line" className="mb-6">
            <TabsTrigger value="draft-rewind" className="px-4">
              Draft Rewind
            </TabsTrigger>
            <TabsTrigger value="transactions" className="px-4">
              Transactions
            </TabsTrigger>
          </TabsList>

          {/* Draft Rewind tab */}
          <TabsContent value="draft-rewind">
            <DraftRewindView />
          </TabsContent>

          {/* Transactions tab */}
          <TabsContent value="transactions" className="space-y-4">
            {/* Year filter */}
            <Card>
              <CardContent className="p-4">
                <div className="flex items-center gap-4">
                  <span className="text-sm font-medium" style={{ color: "var(--text-primary)" }}>
                    Season
                  </span>
                  {yearsLoading ? (
                    <Skeleton className="h-8 w-32" />
                  ) : (
                    <Select
                      value={String(selectedYear)}
                      onValueChange={(v) => changeYear(parseInt(v))}
                    >
                      <SelectTrigger aria-label="Season" className="w-32">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {availableYears.map((year) => (
                          <SelectItem key={year} value={String(year)}>
                            {year}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  )}
                  {!txLoading && txTotal > 0 && (
                    <span className="text-sm" style={{ color: "var(--text-muted)" }}>
                      {txTotal.toLocaleString()} transactions
                    </span>
                  )}
                </div>
              </CardContent>
            </Card>

            {txError && <ErrorState message={txError.message} />}

            <Card>
              <CardContent className="p-6">
                {txLoading ? (
                  <div className="space-y-2">
                    <Skeleton className="h-10 w-full" />
                    <Skeleton className="h-10 w-full" />
                    <Skeleton className="h-10 w-full" />
                    <Skeleton className="h-10 w-full" />
                    <Skeleton className="h-10 w-full" />
                  </div>
                ) : !transactions || transactions.length === 0 ? (
                  <EmptyState title={`No transactions found for ${selectedYear}`} />
                ) : (
                  <DataTable
                    columns={transactionColumns}
                    rows={transactions}
                    rowKey={(tx) => String(tx.id)}
                  />
                )}
              </CardContent>
            </Card>

            {txTotalPages > 1 && (
              <div className="flex items-center justify-between">
                <Button
                  variant="outline"
                  onClick={() => goToPage(page - 1)}
                  disabled={page <= 1 || txLoading}
                >
                  Previous
                </Button>
                <span className="text-sm" style={{ color: "var(--text-secondary)" }}>
                  Page {page} of {txTotalPages}
                </span>
                <Button
                  variant="outline"
                  onClick={() => goToPage(page + 1)}
                  disabled={page >= txTotalPages || txLoading}
                >
                  Next
                </Button>
              </div>
            )}
          </TabsContent>
        </Tabs>
      </section>
    </div>
  );
}
