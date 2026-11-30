"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";

import * as api from "@/lib/api";
import type { Session, User } from "@/lib/types";

type Status = "loading" | "anonymous" | "authenticated";

interface AuthContextValue {
  status: Status;
  user: User | null;
  login: (email: string, password: string) => Promise<void>;
  register: (email: string, name: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [state, setState] = useState<{ status: Status; user: User | null }>({ status: "loading", user: null });

  useEffect(() => {
    // Every session change anywhere (login, a silent refresh, a failed refresh
    // after the cookie expired) flows into React state through this one hook.
    api.subscribeSession((s: Session | null) =>
      setState(s ? { status: "authenticated", user: s.user } : { status: "anonymous", user: null }),
    );

    // On load, turn the HttpOnly refresh cookie into an access token (if there is one).
    // refreshSession is single-flight, so React Strict Mode's double effect costs one request.
    let alive = true;
    api.refreshSession().then(() => {
      // Offline at startup returns null without notifying: do not stay "loading" forever.
      if (alive) setState((cur) => (cur.status === "loading" ? { status: "anonymous", user: null } : cur));
    });
    return () => {
      alive = false;
    };
  }, []);

  const login = useCallback(async (email: string, password: string) => {
    await api.login(email, password);
  }, []);
  const register = useCallback(async (email: string, name: string, password: string) => {
    await api.register(email, name, password);
  }, []);
  const logout = useCallback(async () => {
    await api.logout().catch(() => {}); // this tab is signed out either way
  }, []);

  const value = useMemo(() => ({ ...state, login, register, logout }), [state, login, register, logout]);
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used inside <AuthProvider>");
  return ctx;
}
