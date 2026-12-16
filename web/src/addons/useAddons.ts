import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getAddons } from "../lib/client";
import { useEvents, useEventsConnected } from "../lib/events";

export const ADDONS_KEY = ["addons"] as const;

/** Installed add-ons, shared by the Add-ons page and the sidebar. Re-read on an `addon` event; 30 s poll as fallback. */
export function useAddons() {
  const qc = useQueryClient();
  const connected = useEventsConnected(["addon"]);
  useEvents(["addon"], () => { void qc.invalidateQueries({ queryKey: ADDONS_KEY }); });
  return useQuery({
    queryKey: ADDONS_KEY,
    queryFn: ({ signal }) => getAddons(signal),
    refetchInterval: connected ? false : 30_000,
    retry: false,
  });
}
