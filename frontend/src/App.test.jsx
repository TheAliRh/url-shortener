import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App.jsx";

const link = (code, created = "2026-10-20T10:00:00Z") => ({
    id: 1, short_url: code, long_url: `https://example.com/${code}`, created_at: created,
});
const reply = (status, body) => ({ status, body });
const signedIn = () => localStorage.setItem("session", JSON.stringify({ token: "st_test", email: "a@x.io" }));
const session = { user: { id: 1, email: "a@x.io" }, token: "st_new" };

// Replaces fetch with a route table: "METHOD /path" -> reply, Error (network failure) or function.
function mockApi(routes) {
    const calls = [];
    vi.stubGlobal("fetch", vi.fn(async (url, init = {}) => {
        const key = `${init.method ?? "GET"} ${url}`;
        const call = { key, body: init.body && JSON.parse(init.body), headers: init.headers ?? {} };
        calls.push(call);
        const route = routes[key];
        if (!route) throw new Error(`unexpected request: ${key}`);
        const out = typeof route === "function" ? await route(call) : route;
        if (out instanceof Error) throw out;
        return new Response(out.body === undefined ? null : JSON.stringify(out.body), {
            status: out.status ?? 200, headers: { "Content-Type": "application/json" },
        });
    }));
    return calls;
}

beforeEach(() => localStorage.clear());
afterEach(() => vi.unstubAllGlobals());

describe("signing in", () => {
    it("shows the sign-in form when there is no session", () => {
        mockApi({});
        render(<App />);
        expect(screen.getByRole("heading", { name: "Welcome back." })).toBeInTheDocument();
    });

    it("signs in, stores the session and shows the dashboard", async () => {
        const calls = mockApi({
            "POST /api/auth/login": reply(200, session),
            "GET /api/url/": reply(200, { urls: [link("abc1234")] }),
        });
        const user = userEvent.setup();
        render(<App />);

        await user.type(screen.getByLabelText("Email"), "a@x.io");
        await user.type(screen.getByLabelText("Password"), "correct horse battery");
        await user.click(screen.getByRole("button", { name: "Sign in" }));

        expect(await screen.findByText("abc1234")).toBeInTheDocument();
        expect(calls[0].body).toEqual({ email: "a@x.io", password: "correct horse battery" });
        expect(calls[1].headers.Authorization).toBe("Bearer st_new");
        expect(JSON.parse(localStorage.getItem("session"))).toEqual({ token: "st_new", email: "a@x.io" });
    });

    it("shows the server's message when the credentials are wrong, and stays on the form", async () => {
        mockApi({ "POST /api/auth/login": reply(401, { error: "Invalid email or password" }) });
        const user = userEvent.setup();
        render(<App />);

        await user.type(screen.getByLabelText("Email"), "a@x.io");
        await user.type(screen.getByLabelText("Password"), "wrong");
        await user.click(screen.getByRole("button", { name: "Sign in" }));

        expect(await screen.findByRole("alert")).toHaveTextContent("Invalid email or password");
        expect(screen.getByRole("button", { name: "Sign in" })).toBeEnabled();
        expect(localStorage.getItem("session")).toBeNull();
    });

    it("explains a network failure instead of showing 'Failed to fetch'", async () => {
        mockApi({ "POST /api/auth/login": new TypeError("Failed to fetch") });
        const user = userEvent.setup();
        render(<App />);

        await user.type(screen.getByLabelText("Email"), "a@x.io");
        await user.type(screen.getByLabelText("Password"), "whatever");
        await user.click(screen.getByRole("button", { name: "Sign in" }));

        const alert = await screen.findByRole("alert");
        expect(alert).toHaveTextContent("Can't reach the server");
        expect(alert).not.toHaveTextContent("Failed to fetch");
    });

    it("disables the form and shows progress while the request is running", async () => {
        let finish;
        mockApi({
            "POST /api/auth/login": () => new Promise((r) => { finish = () => r(reply(401, { error: "nope" })); }),
        });
        const user = userEvent.setup();
        render(<App />);
        await user.type(screen.getByLabelText("Email"), "a@x.io");
        await user.type(screen.getByLabelText("Password"), "whatever");
        await user.click(screen.getByRole("button", { name: "Sign in" }));

        expect(screen.getByRole("button", { name: "Signing in…" })).toBeDisabled();
        expect(screen.getByLabelText("Email")).toBeDisabled();
        finish();
        expect(await screen.findByRole("alert")).toBeInTheDocument();
        expect(screen.getByLabelText("Email")).toBeEnabled();
    });

    it("switches to sign-up, which posts to the signup endpoint", async () => {
        const calls = mockApi({
            "POST /api/auth/signup": reply(201, session),
            "GET /api/url/": reply(200, { urls: [] }),
        });
        const user = userEvent.setup();
        render(<App />);

        await user.click(screen.getByRole("button", { name: "Create an account" }));
        expect(screen.getByText("Use at least 10 characters.")).toBeInTheDocument();
        await user.type(screen.getByLabelText("Email"), "new@x.io");
        await user.type(screen.getByLabelText("Password"), "correct horse battery");
        await user.click(screen.getByRole("button", { name: "Create account" }));

        expect(await screen.findByText(/No links yet/)).toBeInTheDocument();
        expect(calls[0].key).toBe("POST /api/auth/signup");
    });

    it("shows a duplicate-email error from sign-up", async () => {
        mockApi({ "POST /api/auth/signup": reply(409, { error: "Email already registered" }) });
        const user = userEvent.setup();
        render(<App />);
        await user.click(screen.getByRole("button", { name: "Create an account" }));
        await user.type(screen.getByLabelText("Email"), "a@x.io");
        await user.type(screen.getByLabelText("Password"), "correct horse battery");
        await user.click(screen.getByRole("button", { name: "Create account" }));

        expect(await screen.findByRole("alert")).toHaveTextContent("Email already registered");
    });
});

describe("the link list", () => {
    it("shows a loading state, then the empty state", async () => {
        signedIn();
        let release;
        mockApi({
            "GET /api/url/": async () => { await new Promise((r) => { release = r; }); return reply(200, { urls: [] }); },
        });
        render(<App />);

        expect(await screen.findByText("Loading your links…")).toBeInTheDocument();
        expect(screen.queryByText(/No links yet/)).not.toBeInTheDocument();
        release();
        expect(await screen.findByText(/No links yet/)).toBeInTheDocument();
        expect(screen.queryByText("Loading your links…")).not.toBeInTheDocument();
    });

    it("lists links newest first", async () => {
        signedIn();
        mockApi({
            "GET /api/url/": reply(200, { urls: [link("older00", "2026-01-01T00:00:00Z"), link("newer00", "2026-06-01T00:00:00Z")] }),
        });
        render(<App />);
        const rows = await screen.findAllByRole("listitem");
        expect(within(rows[0]).getByText("newer00")).toBeInTheDocument();
        expect(within(rows[1]).getByText("older00")).toBeInTheDocument();
    });

    it("shows an error with a retry button, not a misleading empty state, when loading fails", async () => {
        signedIn();
        let attempts = 0;
        mockApi({
            "GET /api/url/": () => (++attempts === 1
                ? reply(500, { error: "Internal server error" })
                : reply(200, { urls: [link("abc1234")] })),
        });
        const user = userEvent.setup();
        render(<App />);

        expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load your links. Internal server error");
        expect(screen.queryByText(/No links yet/)).not.toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: "Try again" }));
        expect(await screen.findByText("abc1234")).toBeInTheDocument();
        expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });

    it("signs out with a notice when the session has expired (401)", async () => {
        signedIn();
        mockApi({ "GET /api/url/": reply(401, { error: "Unauthorized" }) });
        render(<App />);

        expect(await screen.findByRole("heading", { name: "Welcome back." })).toBeInTheDocument();
        expect(screen.getByRole("status")).toHaveTextContent("Your session expired");
        expect(localStorage.getItem("session")).toBeNull();
    });

    it("shows an error screen instead of a blank page if rendering crashes", async () => {
        signedIn();
        vi.spyOn(console, "error").mockImplementation(() => { }); // React logs the caught error
        mockApi({ "GET /api/url/": reply(200, { urls: [link("abc1234", "not-a-date")] }) });
        render(<App />);

        expect(await screen.findByRole("heading", { name: "Something went wrong." })).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Reload the page" })).toBeInTheDocument();
        vi.restoreAllMocks();
    });
});

describe("shortening a link", () => {
    const dashboard = (extra = {}) => ({ "GET /api/url/": reply(200, { urls: [] }), ...extra });

    it("adds https:// to a bare domain, sends the token, and shows the new link", async () => {
        signedIn();
        const calls = mockApi(dashboard({
            "POST /api/url/shorten": reply(200, { short_url: "http://localhost:3000/zzzzzzz" }),
        }));
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);

        await user.type(screen.getByLabelText("Long link"), "example.com/page");
        await user.click(screen.getByRole("button", { name: "Shorten" }));

        expect(await screen.findByText("localhost:3000/zzzzzzz")).toBeInTheDocument();
        const post = calls.find((c) => c.key === "POST /api/url/shorten");
        expect(post.body).toEqual({ long_url: "https://example.com/page" });
        expect(post.headers.Authorization).toBe("Bearer st_test");
        expect(screen.getByText("zzzzzzz")).toBeInTheDocument(); // also added to the list
        expect(screen.getByLabelText("Long link")).toHaveValue("");
        expect(screen.queryByText(/No links yet/)).not.toBeInTheDocument();
    });

    it("does not send an empty request", async () => {
        signedIn();
        const calls = mockApi(dashboard());
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);

        await user.click(screen.getByRole("button", { name: "Shorten" }));
        expect(screen.getByRole("alert")).toHaveTextContent("Paste a link to shorten.");
        expect(calls.some((c) => c.key.startsWith("POST"))).toBe(false);
    });

    it("shows the server's reason and keeps what was typed when a link is refused", async () => {
        signedIn();
        mockApi(dashboard({
            "POST /api/url/shorten": reply(422, { error: "This link can't be shortened because it may be unsafe." }),
        }));
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);

        await user.type(screen.getByLabelText("Long link"), "https://bad.example");
        await user.click(screen.getByRole("button", { name: "Shorten" }));

        expect(await screen.findByRole("alert")).toHaveTextContent("may be unsafe");
        expect(screen.getByLabelText("Long link")).toHaveValue("https://bad.example");
        expect(screen.getByRole("button", { name: "Shorten" })).toBeEnabled();
    });

    it("clears the error as soon as the user edits the input", async () => {
        signedIn();
        mockApi(dashboard({ "POST /api/url/shorten": reply(400, { error: "Only valid http and https URLs are allowed" }) }));
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);

        await user.type(screen.getByLabelText("Long link"), "ftp://x");
        await user.click(screen.getByRole("button", { name: "Shorten" }));
        await screen.findByRole("alert");
        await user.type(screen.getByLabelText("Long link"), "y");
        expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });

    it("shows the rate-limit message from the server", async () => {
        signedIn();
        mockApi(dashboard({ "POST /api/url/shorten": reply(429, { error: "Too many requests. Try again in 8 seconds." }) }));
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);
        await user.type(screen.getByLabelText("Long link"), "https://example.com");
        await user.click(screen.getByRole("button", { name: "Shorten" }));

        expect(await screen.findByRole("alert")).toHaveTextContent("Try again in 8 seconds");
    });

    it("falls back to a generic message when the server sends no JSON (e.g. a proxy error page)", async () => {
        signedIn();
        vi.stubGlobal("fetch", vi.fn(async (url, init = {}) => {
            if ((init.method ?? "GET") === "GET") return new Response(JSON.stringify({ urls: [] }), { status: 200 });
            return new Response("<html>Bad Gateway</html>", { status: 502 });
        }));
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);
        await user.type(screen.getByLabelText("Long link"), "https://example.com");
        await user.click(screen.getByRole("button", { name: "Shorten" }));

        expect(await screen.findByRole("alert")).toHaveTextContent("Something went wrong on our side");
    });
});

describe("deleting and signing out", () => {
    const withLink = (extra) => ({ "GET /api/url/": reply(200, { urls: [link("abc1234")] }), ...extra });

    it("asks for confirmation, shows progress, and removes the row", async () => {
        signedIn();
        let finish;
        mockApi(withLink({
            "DELETE /api/url/shortened/abc1234": () => new Promise((r) => { finish = () => r(reply(200, { message: "deleted" })); }),
        }));
        const user = userEvent.setup();
        render(<App />);
        const row = (await screen.findByText("abc1234")).closest("li");

        await user.click(within(row).getByRole("button", { name: "Delete" }));
        await user.click(within(row).getByRole("button", { name: "Confirm delete" }));
        expect(within(row).getByRole("button", { name: "Deleting…" })).toBeDisabled();

        finish();
        await waitFor(() => expect(screen.queryByText("abc1234")).not.toBeInTheDocument());
    });

    it("shows the error on the row that failed and lets the user try again", async () => {
        signedIn();
        let attempts = 0;
        mockApi(withLink({
            "DELETE /api/url/shortened/abc1234": () => (++attempts === 1 ? reply(500, { error: "Internal server error" }) : reply(200, { message: "ok" })),
        }));
        const user = userEvent.setup();
        render(<App />);
        const row = (await screen.findByText("abc1234")).closest("li");

        await user.click(within(row).getByRole("button", { name: "Delete" }));
        await user.click(within(row).getByRole("button", { name: "Confirm delete" }));
        expect(await within(row).findByRole("alert")).toHaveTextContent("Internal server error");
        expect(screen.getByText("abc1234")).toBeInTheDocument();

        await user.click(within(row).getByRole("button", { name: "Delete" }));
        await user.click(within(row).getByRole("button", { name: "Confirm delete" }));
        await waitFor(() => expect(screen.queryByText("abc1234")).not.toBeInTheDocument());
    });

    it("treats 'already deleted' (404) as success", async () => {
        signedIn();
        mockApi(withLink({ "DELETE /api/url/shortened/abc1234": reply(404, { error: "Short URL not found" }) }));
        const user = userEvent.setup();
        render(<App />);
        const row = (await screen.findByText("abc1234")).closest("li");
        await user.click(within(row).getByRole("button", { name: "Delete" }));
        await user.click(within(row).getByRole("button", { name: "Confirm delete" }));
        await waitFor(() => expect(screen.queryByText("abc1234")).not.toBeInTheDocument());
    });

    it("signs out even if the logout request fails", async () => {
        signedIn();
        mockApi({
            "GET /api/url/": reply(200, { urls: [] }),
            "POST /api/auth/logout": new TypeError("Failed to fetch"),
        });
        const user = userEvent.setup();
        render(<App />);
        await screen.findByText(/No links yet/);

        await user.click(screen.getByRole("button", { name: "Sign out" }));
        expect(await screen.findByRole("heading", { name: "Welcome back." })).toBeInTheDocument();
        expect(localStorage.getItem("session")).toBeNull();
    });
});