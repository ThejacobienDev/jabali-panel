import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { apiClient } from "../apiClient";
import { useAuth } from "../auth/AuthContext";
import { PageLoader } from "../components/PageLoader";
import { YaseirCloudLogo } from "../components/YaseirCloudLogo";
import { getActAs } from "../impersonation";
import "./MCPConsent.css";

type ConsentRequest = {
  client_name: string;
  scope: string;
  ticket: string;
};

export function MCPConsent() {
  const { t } = useTranslation();
  const { user, isLoading } = useAuth();
  const { search } = useLocation();
  const navigate = useNavigate();
  const actingAs = Boolean(getActAs());
  const [decision, setDecision] = useState<"allow" | "deny" | null>(null);
  const [failed, setFailed] = useState(false);
  const request = useQuery({
    queryKey: ["mcp-consent", user?.id, search],
    queryFn: async () => {
      const { data } = await apiClient.get<ConsentRequest>(`/mcp-connect/request${search}`);
      return data;
    },
    enabled: Boolean(user && !user.isAdmin && !actingAs && search),
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
  });

  useEffect(() => {
    if (!isLoading && !user && search) {
      sessionStorage.setItem("post_login_return_to", `/mcp-connect${search}`);
      navigate("/login", { replace: true });
    }
  }, [isLoading, user, navigate, search]);

  if (isLoading || (!user && search) || request.isFetching) return <PageLoader />;

  const ticket = request.data?.ticket;
  const canAuthorize = Boolean(ticket && request.data?.scope === "read:domains" && !actingAs && !user?.isAdmin);

  async function decide(allow: boolean) {
    if (!canAuthorize || decision) return;
    setDecision(allow ? "allow" : "deny");
    setFailed(false);
    try {
      const { data } = await apiClient.post<{ redirect_url: string }>("/mcp-connect/decision", { ticket, allow });
      window.location.replace(data.redirect_url);
    } catch {
      setDecision(null);
      setFailed(true);
    }
  }

  return (
    <main className="mcp-consent">
      <section className="mcp-consent__card" aria-labelledby="mcp-consent-title">
        <YaseirCloudLogo height={40} />
        <Typography.Title id="mcp-consent-title" level={2}>{t("mcpBrowser.consentTitle")}</Typography.Title>
        {canAuthorize ? (
          <>
            <Typography.Paragraph>{t("mcpBrowser.consentIntro", { client: request.data?.client_name })}</Typography.Paragraph>
            <dl className="mcp-consent__scope">
              <dt>{t("mcpBrowser.account")}</dt>
              <dd dir="auto">{user?.email}</dd>
              <dt>{t("mcpBrowser.permission")}</dt>
              <dd>{t("mcpBrowser.readOwned")}</dd>
            </dl>
            {failed && <Alert type="error" showIcon message={t("mcpBrowser.requestFailed")} />}
            <div className="mcp-consent__actions">
              <Button disabled={Boolean(decision)} loading={decision === "deny"} onClick={() => void decide(false)}>{t("mcpBrowser.deny")}</Button>
              <Button type="primary" disabled={Boolean(decision)} loading={decision === "allow"} onClick={() => void decide(true)}>{t("mcpBrowser.allow")}</Button>
            </div>
          </>
        ) : (
          <Alert type="warning" showIcon message={t(actingAs || user?.isAdmin ? "mcpBrowser.directLogin" : "mcpBrowser.requestFailed")} />
        )}
      </section>
    </main>
  );
}
