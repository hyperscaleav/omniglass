import { useQuery } from "@tanstack/solid-query";
import { api } from "../api/client";

export const AUTH_STATUS_KEY = ["auth-status"] as const;

// The public /auth/status: whether an owner exists, and whether this server is
// a lab (#1195). It does not change while the console is open, so it is read
// once. A failed read is not retried: the console waits on it before its first
// paint (AuthGuard), and a lab banner is not worth holding the console for.
export function useAuthStatus() {
  return useQuery(() => ({
    queryKey: AUTH_STATUS_KEY,
    queryFn: async () => {
      const { data, error } = await api.GET("/auth/status");
      if (error || !data) throw new Error("auth status");
      return data;
    },
    staleTime: Infinity,
    retry: false,
  }));
}

// isShowcase: a lab asked to render as a showcase (#3225): the same world with
// the lab-only surfaces (the banner, the simulator's doors and cards) hidden.
// Only a lab reports a presentation, so a server that is not one, a status
// still unread and one that failed all read as not a showcase.
export function isShowcase(status: { lab?: boolean; presentation?: string } | undefined): boolean {
  return status?.lab === true && status.presentation === "showcase";
}

// useShowcase: whether this console is a showcase, as an accessor. Every
// lab-only surface asks it, so the rule lives in one place.
export function useShowcase(): () => boolean {
  const status = useAuthStatus();
  return () => isShowcase(status.data);
}
