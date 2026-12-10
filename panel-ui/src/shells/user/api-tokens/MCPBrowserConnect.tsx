import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Collapse, Popconfirm, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { apiClient } from "../../../apiClient";
import { getActAs } from "../../../impersonation";
import "./MCPBrowserConnect.css";

export function MCPBrowserConnect({ manualSetup }: { manualSetup: ReactNode }) {
  const { t } = useTranslation();
  const actingAs = Boolean(getActAs());
  const [revoking, setRevoking] = useState(false);
  const [feedback, setFeedback] = useState<"success" | "error" | null>(null);
  const connection = useQuery({
    queryKey: ["mcp-browser-status", actingAs],
    queryFn: async () => {
      const { data } = await apiClient.get<{ url: string }>("/mcp-connect/status");
      return data;
    },
    enabled: !actingAs,
    retry: false,
  });
  const url = connection.data?.url;
  const command = url ? `codex mcp add yaseir --url ${url}\ncodex mcp login yaseir --scopes read:domains` : "";

  async function revoke() {
    setRevoking(true);
    setFeedback(null);
    try {
      await apiClient.post("/mcp-connect/revoke");
      setFeedback("success");
    } catch {
      setFeedback("error");
    } finally {
      setRevoking(false);
    }
  }

  return (
    <div className="mcp-browser">
      <section className="mcp-browser__primary" aria-labelledby="mcp-browser-title">
        <Typography.Title id="mcp-browser-title" level={4}>{t("mcpBrowser.title")}</Typography.Title>
        <Typography.Paragraph>{t("mcpBrowser.intro")}</Typography.Paragraph>
        {actingAs && <Alert type="info" showIcon message={t("mcpBrowser.directLogin")} />}
        {!actingAs && connection.isError && <Alert type="info" showIcon message={t("mcpBrowser.unavailable")} />}
        {connection.isLoading && <Typography.Text type="secondary">{t("pageLoading")}</Typography.Text>}
        {url && (
          <>
            <div className="mcp-browser__instructions">
              <div>
                <Typography.Text strong>{t("mcpBrowser.codex")}</Typography.Text>
                <Typography.Paragraph className="mcp-browser__code" copyable={{ text: command }} dir="ltr">{command}</Typography.Paragraph>
              </div>
              <div>
                <Typography.Text strong>{t("mcpBrowser.serverUrl")}</Typography.Text>
                <Typography.Paragraph className="mcp-browser__code" copyable={{ text: url }} dir="ltr">{url}</Typography.Paragraph>
              </div>
            </div>
            <Typography.Paragraph type="secondary">{t("mcpBrowser.afterAdd")}</Typography.Paragraph>
            <div className="mcp-browser__footer">
              <Typography.Text>{t("mcpBrowser.readOwned")}</Typography.Text>
              <Popconfirm title={t("mcpBrowser.revokeQuestion")} onConfirm={revoke}>
                <Button loading={revoking}>{t("mcpBrowser.revoke")}</Button>
              </Popconfirm>
            </div>
            {feedback && <Alert type={feedback} showIcon message={t(feedback === "success" ? "mcpBrowser.revoked" : "mcpBrowser.revokeFailed")} />}
          </>
        )}
      </section>
      <Collapse items={[{ key: "manual", label: t("mcpBrowser.manual"), children: manualSetup }]} />
    </div>
  );
}
