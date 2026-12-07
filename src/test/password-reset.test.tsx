import { HttpResponse, http } from "msw";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";
import { getCurrentUserQueryKey } from "@/client/@tanstack/react-query.gen";
import type { EmailInput, ResetPasswordInput, User } from "@/client/types.gen";
import { Route as editRoute } from "@/routes/{-$locale}/password/$token/edit";
import { Route as requestRoute } from "@/routes/{-$locale}/remind_password/new";
import { worker } from "@/test/msw";
import { renderRoute } from "@/test/renderRoute";
import type { RenderedRoute } from "@/test/renderRoute";
import { zEmailInput, zResetPasswordInput } from "@/client/zod.gen";
import { searchOf } from "@/test/search";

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

function openLink(token: string): Promise<RenderedRoute> {
  return renderRoute(editRoute, {
    initialPath: `/ru/password/${token}/edit`,
    path: "/{-$locale}/password/$token/edit",
    // The /ru prefix is what the redirect must keep, and the layout renders the
    // page in the language of that prefix.
  });
}

function openRequestForm(initialPath = "/remind_password/new"): Promise<RenderedRoute> {
  return renderRoute(requestRoute, { initialPath, path: "/{-$locale}/remind_password/new" });
}

function acceptLink(token: string): void {
  worker.use(http.get(`*/password/${token}/edit`, () => new HttpResponse(null, { status: 204 })));
}

describe("password reset", () => {
  it("a valid link signs the visitor in with the new password and takes them home", async () => {
    expect.hasAssertions();

    const received: ResetPasswordInput[] = [];
    acceptLink("good");
    worker.use(
      http.patch("*/password/good", async ({ request }) => {
        received.push(zResetPasswordInput.parse(await request.json()));
        return HttpResponse.json(user);
      }),
    );

    const { router, queryClient } = await openLink("good");

    // The six-character rule is on the field before anything is submitted.
    await expect.element(page.getByText("Не меньше 6 символов")).toBeVisible();

    await page.getByLabelText("Новый пароль *").fill("new-password");
    await page.getByRole("button", { name: "Сохранить пароль" }).click();

    await expect.poll(() => router.state.location.pathname).toBe("/ru");
    expect(received).toStrictEqual([{ password: "new-password" }]);
    expect(queryClient.getQueryData(getCurrentUserQueryKey())).toStrictEqual({ user });
  }, 60_000);

  it("a refused link sends the visitor back to the request form", async () => {
    expect.hasAssertions();

    worker.use(
      http.get("*/password/stale/edit", () =>
        HttpResponse.json({ message: "invalid" }, { status: 404 }),
      ),
    );

    const { router } = await openLink("stale");

    await expect.poll(() => router.state.location.pathname).toBe("/ru/remind_password/new");
    expect(searchOf(router)).toStrictEqual({
      invalid: true,
    });
  }, 60_000);

  it("a short password is refused before it is sent", async () => {
    expect.hasAssertions();

    let submitted = false;
    acceptLink("short");
    worker.use(
      http.patch("*/password/short", () => {
        submitted = true;
        return HttpResponse.json(user);
      }),
    );

    const { router } = await openLink("short");

    await page.getByLabelText("Новый пароль *").fill("12345");
    await page.getByRole("button", { name: "Сохранить пароль" }).click();

    await expect
      .element(page.getByLabelText("Новый пароль *"))
      .toHaveAttribute("aria-invalid", "true");
    expect(submitted).toBe(false);
    expect(router.state.location.pathname).toBe("/ru/password/short/edit");
  }, 60_000);

  it("the request form says a refused link is no longer valid", async () => {
    expect.hasAssertions();

    await openRequestForm("/remind_password/new?invalid=true");

    await expect
      .element(page.getByText("This password reset link is invalid or has expired."))
      .toBeVisible();
  }, 60_000);

  it("the request form confirms the same way for any email", async () => {
    expect.hasAssertions();

    const received: EmailInput[] = [];
    worker.use(
      http.post("*/remind_password", async ({ request }) => {
        received.push(zEmailInput.parse(await request.json()));
        return new HttpResponse(null, { status: 204 });
      }),
    );

    await openRequestForm();

    await page.getByLabelText("Email *").fill("nobody@example.com");
    await page.getByRole("button", { name: "Reset password" }).click();

    await expect
      .element(
        page.getByText("If an account exists for this email, we've sent a password reset link."),
      )
      .toBeVisible();
    expect(received).toStrictEqual([{ email: "nobody@example.com" }]);
  }, 60_000);
});
