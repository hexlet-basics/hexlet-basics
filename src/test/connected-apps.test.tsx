import { HttpResponse, http } from "msw";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";
import type { ConnectedApp, User } from "@/client/types.gen";
import { Route as connectedAppsRoute } from "@/routes/{-$locale}/account/connected_apps";
import { worker } from "@/test/msw";
import { renderRoute } from "@/test/renderRoute";
import type { RenderedRoute } from "@/test/renderRoute";

// The Connected Apps page, driven through its real route with the API faked at
// the HTTP boundary: the list, the confirm step, the revoke and its refresh.

const user: User = {
  admin: false,
  assistantMessagesCount: 0,
  canAccessAdmin: false,
  createdAt: "2026-09-01T00:00:00Z",
  createdAtAsTimestamp: null,
  email: "dora@example.com",
  firstName: "Dora",
  id: 1,
  lastName: null,
  name: "Dora",
  type: "user",
};

const claude: ConnectedApp = {
  connectedAt: "2026-10-01T12:00:00Z",
  id: 7,
  name: "Claude Code",
  scopes: ["catalog:read", "progress:read", "offline_access"],
};

const documentApp: ConnectedApp = {
  clientHost: "helper.example.com",
  connectedAt: "2026-10-05T12:00:00Z",
  id: 8,
  name: "Editor Helper",
  scopes: ["catalog:read", "something:new"],
};

function openPage(
  apps: ConnectedApp[],
  visitor: User | null = user,
): { result: Promise<RenderedRoute>; setApps: (next: ConnectedApp[]) => ConnectedApp[] } {
  let current = apps;
  worker.use(http.get("*/api/oauth/connected_apps", () => HttpResponse.json({ items: current })));
  const result = renderRoute(connectedAppsRoute, {
    initialPath: "/account/connected_apps",
    path: "/{-$locale}/account/connected_apps",
    user: visitor,
  });
  return { result, setApps: (next: ConnectedApp[]) => (current = next) };
}

describe("connected apps", () => {
  it("a guest is sent to sign in first", async () => {
    expect.hasAssertions();

    const { result } = openPage([], null);
    const { router } = await result;

    await expect.poll(() => router.state.location.pathname).toBe("/session/new");
  }, 60_000);

  it("each app shows its name, what it may do and, for a document client, its host", async () => {
    expect.hasAssertions();

    await openPage([claude, documentApp]).result;

    await expect.element(page.getByText("Claude Code")).toBeVisible();
    await expect.element(page.getByText("Read the course catalog").first()).toBeVisible();
    await expect.element(page.getByText("Read your progress in courses")).toBeVisible();
    await expect.element(page.getByText("Keep access until you revoke it")).toBeVisible();
    await expect.element(page.getByText("Editor Helper")).toBeVisible();
    await expect.element(page.getByText(/helper\.example\.com/u)).toBeVisible();
    // A scope the page has no words for is shown as it is.
    await expect.element(page.getByText("something:new")).toBeVisible();
  }, 60_000);

  it("without apps the page says so", async () => {
    expect.hasAssertions();

    await openPage([]).result;

    await expect.element(page.getByText("You have not connected any applications.")).toBeVisible();
  }, 60_000);

  it("disconnecting asks first, and only a yes revokes the app and refreshes the list", async () => {
    expect.hasAssertions();

    const revoked: string[] = [];
    const { result, setApps } = openPage([claude, documentApp]);
    worker.use(
      http.delete("*/api/oauth/connected_apps/:id", ({ params }) => {
        revoked.push(String(params.id));
        setApps([documentApp]);
        return new HttpResponse(null, { status: 204 });
      }),
    );
    await result;

    await page.getByRole("button", { name: "Disconnect" }).first().click();

    await expect.element(page.getByText(/Disconnect “Claude Code”\?/u)).toBeVisible();

    // Backing out revokes nothing.
    await page.getByRole("button", { name: "No" }).click();

    expect(revoked).toStrictEqual([]);

    await page.getByRole("button", { name: "Disconnect" }).first().click();
    await page.getByRole("dialog").getByRole("button", { name: "Disconnect" }).click();

    await expect.element(page.getByText("The application was disconnected")).toBeVisible();
    expect(revoked).toStrictEqual(["7"]);
    await expect.element(page.getByText("Editor Helper")).toBeVisible();
    await expect.poll(() => page.getByText("Claude Code").elements().length).toBe(0);
  }, 60_000);

  it("a failed revoke says so and keeps the app listed", async () => {
    expect.hasAssertions();

    const { result } = openPage([claude]);
    worker.use(
      http.delete("*/api/oauth/connected_apps/:id", () =>
        HttpResponse.json({ message: "boom" }, { status: 500 }),
      ),
    );
    await result;

    await page.getByRole("button", { name: "Disconnect" }).first().click();
    await page.getByRole("dialog").getByRole("button", { name: "Disconnect" }).click();

    await expect
      .element(page.getByText("Could not disconnect the application. Please try again."))
      .toBeVisible();
    await expect.element(page.getByText("Claude Code")).toBeVisible();
  }, 60_000);
});
