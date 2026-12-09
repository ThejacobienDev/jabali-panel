// GH #1920 (johnnyq): DNS records live under DNS > Zones. The old per-domain
// URLs (/yaseir-admin/domains/:id/dns, and the tenant Web Domain page's DNS tab
// at /yaseir-panel/domains/:id/dns) stay valid for bookmarks and links, and
// land on the zone's records page in the same shell.
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { DomainDNSRedirect } from "./DomainDNSRedirect";

function Here() {
  const { pathname } = useLocation();
  return <div>at:{pathname}</div>;
}

const renderAt = (url: string) =>
  render(
    <MemoryRouter initialEntries={[url]}>
      <Routes>
        <Route path="/yaseir-admin/domains/:id/dns" element={<DomainDNSRedirect />} />
        <Route path="/yaseir-panel/domains/:id/dns" element={<DomainDNSRedirect />} />
        <Route path="/yaseir-admin/dns/:id" element={<Here />} />
        <Route path="/yaseir-panel/dns/:id" element={<Here />} />
      </Routes>
    </MemoryRouter>,
  );

describe("DomainDNSRedirect (GH #1920)", () => {
  it.each([
    ["/yaseir-admin/domains/d1/dns", "/yaseir-admin/dns/d1"],
    ["/yaseir-panel/domains/d1/dns", "/yaseir-panel/dns/d1"],
  ])("sends %s to %s", (from, to) => {
    renderAt(from);
    expect(screen.getByText(`at:${to}`)).toBeInTheDocument();
  });
});
