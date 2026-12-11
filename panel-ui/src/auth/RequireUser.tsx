// RequireUser.tsx — route guard for the user shell.
//
// Authenticated admins get bounced to the admin shell, matching the
// pre-M21 RoleGate behavior: an admin typing /yaseir-panel manually
// shouldn't land in the user UI.
//
// Unauthenticated visitors go to /login (same as RequireAuth).
import type { ReactNode } from "react";
import { Navigate } from "react-router";
import { PageLoader } from "../components/PageLoader";

import { useAuth } from "./AuthContext";

const ADMIN_HOME = "/yaseir-admin";

export const RequireUser = ({ children }: { children: ReactNode }) => {
  const { user, isAdmin, isLoading } = useAuth();

  if (isLoading) {
    return <PageLoader />;
  }

  if (!user) {
    return <Navigate to="/login" replace />;
  }

  if (isAdmin) {
    return <Navigate to={ADMIN_HOME} replace />;
  }

  return <>{children}</>;
};
