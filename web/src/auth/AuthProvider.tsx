import { Spin } from "antd";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type PropsWithChildren,
} from "react";

import { API_BASE, ApiError, request, setToken, clearToken, getToken } from "@/api/client";
import type { LoginResponse, RegisterRequest, User } from "@/api/types";

interface AuthContextValue {
  user: User | null;
  loading: boolean;
  login: (email: string, password: string) => Promise<User>;
  register: (input: RegisterRequest) => Promise<User>;
  logout: () => Promise<void>;
  refresh: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: PropsWithChildren) {
  const [user, setUser] = useState<User | null>(null);
  const [loading, setLoading] = useState(true);

  const refresh = useCallback(async () => {
    if (!getToken()) {
      setUser(null);
      setLoading(false);
      return;
    }
    try {
      const me = await request<User>("/auth/me", {}, "getCurrentUser");
      setUser(me);
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) clearToken();
      setUser(null);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const login = useCallback(async (email: string, password: string) => {
    const response = await request<LoginResponse>(
      "/auth/login",
      {
        method: "POST",
        body: JSON.stringify({ email, password }),
      },
      "login",
    );
    setToken(response.token);
    setUser(response.user);
    return response.user;
  }, []);

  const register = useCallback(async (input: RegisterRequest) => {
    const response = await request<LoginResponse>(
      "/auth/register",
      {
        method: "POST",
        body: JSON.stringify(input),
      },
      "register",
    );
    setToken(response.token);
    setUser(response.user);
    return response.user;
  }, []);

  const logout = useCallback(async () => {
    try {
      await request<void>("/auth/logout", { method: "POST" }, "logout");
    } finally {
      clearToken();
      setUser(null);
      window.location.assign("/login");
    }
  }, []);

  const value = useMemo(
    () => ({ user, loading, login, register, logout, refresh }),
    [user, loading, login, register, logout, refresh],
  );

  if (loading) {
    return (
      <div className="auth-boot" aria-live="polite">
        <div className="brand-mark brand-mark--dark" />
        <Spin size="small" />
        <span>正在恢复工作台</span>
      </div>
    );
  }

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const value = useContext(AuthContext);
  if (!value) throw new Error("useAuth must be used inside AuthProvider");
  return value;
}

export function hasRole(user: User | null, roles: User["role"][]): boolean {
  return Boolean(user && roles.includes(user.role));
}

export { API_BASE };
