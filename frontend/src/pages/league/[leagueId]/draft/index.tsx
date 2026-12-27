import { useEffect } from "react";
import { useRouter } from "next/router";

// Draft Rewind now lives on the Transactions page as its default tab; this
// route keeps shared links (with year, view, rank and pick) working.
export default function DraftRewindRedirect() {
  const router = useRouter();

  useEffect(() => {
    if (!router.isReady) return;
    void router.replace({ pathname: "/league/[leagueId]/transactions", query: router.query });
  }, [router]);

  return null;
}
