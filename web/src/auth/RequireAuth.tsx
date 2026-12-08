import { Navigate, useLocation } from "react-router-dom";
import type { PropsWithChildren } from "react";

import { useAuth } from "@/auth/AuthProvider";
import type { Role } from "@/api/types";

export function RequireAuth({ children }: PropsWithChildren) {
  const { user } = useAuth();
  const location = useLocation();
  if (!user) {
    return <Navigate to="/login" replace state={{ from: location.pathname }} />;
  }
  return children;
}

export function RequireRole({
  roles,
  children,
}: PropsWithChildren<{ roles: Role[] }>) {
  const { user } = useAuth();
  if (!user || !roles.includes(user.role)) {
    return <Navigate to="/incidents" replace />;
  }
  return children;
}
