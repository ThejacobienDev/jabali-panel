import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import i18n, { setLanguage } from "../i18n";
import { ThemeModeProvider } from "../theme/ThemeModeContext";
import { JabaliHeader, navSearchOptions } from "./JabaliHeader";

vi.mock("../auth/AuthContext", () => ({
  useAuth: () => ({ user: null }),
}));
vi.mock("./InstallAppButton", () => ({ InstallAppButton: () => null }));
vi.mock("./JabaliTitle", () => ({ JabaliTitle: () => null }));
vi.mock("./NotificationBell", () => ({
  NotificationBell: () => <button type="button">Test notifications</button>,
}));

// Mock translator: nav labels are keys ("menu.users") -> localized text ("Users").
const t = (k: string): string =>
  (({ "menu.dashboard": "Dashboard", "menu.users": "Users", "menu.domains": "Domains" }) as Record<string, string>)[
    k
  ] ?? k;

const nav = [
  { label: "menu.dashboard", path: "/yaseir-admin/dashboard" },
  { label: "menu.users", path: "/yaseir-admin/users" },
  { label: "menu.domains", path: "/yaseir-admin/domains" },
];

describe("navSearchOptions (GH #455)", () => {
  it("displays the TRANSLATED label, not the raw key", () => {
    const opts = navSearchOptions(nav, "", t);
    expect(opts.map((o) => o.label)).toEqual(["Dashboard", "Users", "Domains"]);
    expect(opts.map((o) => o.value)).toEqual([
      "page:/yaseir-admin/dashboard",
      "page:/yaseir-admin/users",
      "page:/yaseir-admin/domains",
    ]);
  });

  it("filters on the TRANSLATED text", () => {
    expect(navSearchOptions(nav, "user", t).map((o) => o.label)).toEqual(["Users"]);
  });

  it("does NOT match against the raw key (the bug)", () => {
    // "menu." prefixes every key; filtering on the localized text must ignore it.
    expect(navSearchOptions(nav, "menu", t)).toHaveLength(0);
  });
});

describe("header language selector", () => {
  it("offers Arabic and English and stays on the left of notifications after switching direction", async () => {
    await setLanguage("en");
    render(
      <MemoryRouter initialEntries={["/yaseir-panel/api-tokens"]}>
        <ThemeModeProvider>
          <JabaliHeader />
        </ThemeModeProvider>
      </MemoryRouter>,
    );
    const notifications = screen.getByRole("button", { name: "Test notifications" });
    const language = screen.getByRole("button", { name: "Language" });
    expect(language.compareDocumentPosition(notifications) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    try {
      fireEvent.click(language);
      const menu = await screen.findByRole("menu");
      expect(within(menu).getAllByRole("menuitem")).toHaveLength(2);
      expect(within(menu).getByRole("menuitem", { name: "English" })).toBeInTheDocument();
      fireEvent.click(within(menu).getByRole("menuitem", { name: "العربية" }));

      const arabicLanguage = await screen.findByRole("button", { name: i18n.t("menu.language", { lng: "ar" }) });
      expect(document.documentElement).toHaveAttribute("dir", "rtl");
      expect(notifications.compareDocumentPosition(arabicLanguage) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    } finally {
      await act(() => setLanguage("en"));
    }
  });
});
