import { Component, useCallback, useEffect, useState } from "react";

const API = import.meta.env.VITE_API_URL ?? "";
const SHORT_BASE =
  import.meta.env.VITE_SHORT_BASE ?? `${window.location.origin}/`;
const fmtDate = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });
const TIMEOUT_MS = 20_000;

/* ------------------------------------------------------------------ api */

class ApiError extends Error {
  constructor(message, status = 0) {
    super(message);
    this.status = status; // 0 = no response (offline, timeout)
  }
}

// Used only when the server's reply has no readable { error } message.
const FALLBACK = {
  400: "That request wasn't valid.",
  401: "Please sign in again.",
  404: "Not found.",
  413: "That's too large to send.",
  429: "Too many requests. Please wait a moment and try again.",
};

async function api(path, { method = "GET", body, token } = {}) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), TIMEOUT_MS);
  try {
    let res;
    try {
      res = await fetch(API + path, {
        method,
        signal: ctrl.signal,
        headers: {
          ...(body && { "Content-Type": "application/json" }),
          ...(token && { Authorization: `Bearer ${token}` }),
        },
        body: body && JSON.stringify(body),
      });
    } catch (err) {
      throw new ApiError(
        err.name === "AbortError"
          ? "The server took too long to respond. Please try again."
          : "Can't reach the server. Check your connection and try again."
      );
    }

    const data = res.status === 204 ? null : await res.json().catch(() => null);
    if (!res.ok) {
      throw new ApiError(
        data?.error ??
        FALLBACK[res.status] ??
        (res.status >= 500 ? "Something went wrong on our side. Please try again." : "Something went wrong."),
        res.status
      );
    }
    return data;
  } finally {
    clearTimeout(timer);
  }
}

function loadSession() {
  try { return JSON.parse(localStorage.getItem("session")); } catch { return null; }
}
function saveSession(s) {
  try {
    if (s) localStorage.setItem("session", JSON.stringify(s));
    else localStorage.removeItem("session");
  } catch { /* storage unavailable */ }
}

// "example.com/page" -> "https://example.com/page"
function withScheme(v) {
  v = v.trim();
  return /^[a-z][a-z0-9+.-]*:\/\//i.test(v) ? v : `https://${v}`;
}
const sortNewest = (list) => [...list].sort((a, b) => new Date(b.created_at) - new Date(a.created_at));

/* ------------------------------------------------------------------ app */

// Catches render errors so a bug shows a message instead of a blank page.
class ErrorBoundary extends Component {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <div className="wrap">
        <h1>Something went wrong.</h1>
        <button className="primary fit" onClick={() => window.location.reload()}>Reload the page</button>
      </div>
    );
  }
}

export default function App() {
  return <ErrorBoundary><Root /></ErrorBoundary>;
}

function Root() {
  const [session, setSession] = useState(loadSession);
  const [notice, setNotice] = useState("");
  const [signingOut, setSigningOut] = useState(false);

  const update = useCallback((s) => { saveSession(s); setSession(s); setNotice(""); }, []);
  const expire = useCallback(() => {
    saveSession(null);
    setSession(null);
    setNotice("Your session expired. Please sign in again.");
  }, []);

  async function signOut() {
    setSigningOut(true);
    try { await api("/api/auth/logout", { method: "POST", token: session.token }); } catch { /* token may already be invalid */ }
    setSigningOut(false);
    update(null);
  }

  return (
    <div className="wrap">
      <header>
        <span className="brand">shrt</span>
        {session && (
          <div className="who">
            <span>{session.email}</span>
            <button className="ghost" onClick={signOut} disabled={signingOut}>
              {signingOut ? "Signing out…" : "Sign out"}
            </button>
          </div>
        )}
      </header>
      {session
        ? <Dashboard session={session} onExpire={expire} />
        : <AuthForm onAuth={update} notice={notice} />}
    </div>
  );
}

function AuthForm({ onAuth, notice }) {
  const [mode, setMode] = useState("login"); // matches /api/auth/<mode>
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const signup = mode === "signup";

  async function submit(e) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const d = await api(`/api/auth/${mode}`, { method: "POST", body: { email: email.trim(), password } });
      onAuth({ token: d.token, email: d.user.email });
    } catch (err) {
      setError(err.message);
      setBusy(false);
    }
  }

  return (
    <main>
      <h1>{signup ? "Create your account." : "Welcome back."}</h1>
      {notice && !error && <p className="notice" role="status">{notice}</p>}
      <form className="stack" onSubmit={submit} aria-busy={busy}>
        <input type="email" aria-label="Email" placeholder="Email" autoComplete="email"
          value={email} onChange={(e) => setEmail(e.target.value)} disabled={busy} required />
        <input type="password" aria-label="Password" placeholder="Password"
          autoComplete={signup ? "new-password" : "current-password"}
          value={password} onChange={(e) => setPassword(e.target.value)}
          minLength={signup ? 10 : undefined} disabled={busy} required />
        {signup && <p className="hint">Use at least 10 characters.</p>}
        <button className="primary" disabled={busy}>
          {busy ? (signup ? "Creating account…" : "Signing in…") : signup ? "Create account" : "Sign in"}
        </button>
      </form>
      {error && <p className="error" role="alert">{error}</p>}
      <p className="switch">
        {signup ? "Already have an account? " : "New here? "}
        <button className="link" disabled={busy}
          onClick={() => { setMode(signup ? "login" : "signup"); setError(""); }}>
          {signup ? "Sign in" : "Create an account"}
        </button>
      </p>
    </main>
  );
}

function Dashboard({ session, onExpire }) {
  const [url, setUrl] = useState("");
  const [links, setLinks] = useState(null); // null = still loading
  const [listError, setListError] = useState("");
  const [formError, setFormError] = useState("");
  const [fresh, setFresh] = useState(null);
  const [busy, setBusy] = useState(false);
  const [attempt, setAttempt] = useState(0);

  // Every call goes through here: a 401 means the session is gone, so sign out.
  const call = useCallback(async (path, opts) => {
    try {
      return await api(path, { ...opts, token: session.token });
    } catch (err) {
      if (err.status === 401) onExpire();
      throw err;
    }
  }, [session.token, onExpire]);

  useEffect(() => {
    let cancelled = false;
    call("/api/url/")
      .then((d) => { if (!cancelled) setLinks(sortNewest(d.urls ?? [])); })
      .catch((err) => { if (!cancelled && err.status !== 401) setListError(err.message); });
    return () => { cancelled = true; };
  }, [call, attempt]);

  function retry() {
    setListError("");
    setLinks(null);
    setAttempt((n) => n + 1);
  }

  async function shorten(e) {
    e.preventDefault();
    if (!url.trim()) {
      setFormError("Paste a link to shorten.");
      return;
    }
    const longURL = withScheme(url);
    setBusy(true);
    setFormError("");
    try {
      const d = await call("/api/url/shorten", { method: "POST", body: { long_url: longURL } });
      setFresh(d.short_url);
      setUrl("");
      const code = d.short_url.split("/").pop();
      setLinks((l) => l && [{ short_url: code, long_url: longURL, created_at: new Date().toISOString() }, ...l]);
    } catch (err) {
      if (err.status !== 401) setFormError(err.message);
    } finally {
      setBusy(false);
    }
  }

  // Throws on failure so the row can show the error next to the link.
  async function remove(code) {
    try {
      await call(`/api/url/shortened/${code}`, { method: "DELETE" });
    } catch (err) {
      if (err.status !== 404) throw err; // already gone: just drop it from the list
    }
    setLinks((l) => l.filter((x) => x.short_url !== code));
    setFresh((f) => (f?.endsWith(`/${code}`) ? null : f));
  }

  return (
    <main>
      <h1>Make long links short.</h1>
      <form className="shorten" onSubmit={shorten} aria-busy={busy}>
        <input type="text" inputMode="url" autoCapitalize="off" spellCheck={false}
          aria-label="Long link" placeholder="Paste a long link, https://…"
          value={url} onChange={(e) => { setUrl(e.target.value); setFormError(""); }}
          disabled={busy} />
        <button className="primary" disabled={busy}>{busy ? "Shortening…" : "Shorten"}</button>
      </form>
      {formError && <p className="error" role="alert">{formError}</p>}

      {fresh && (
        <div className="result">
          <a href={fresh} target="_blank" rel="noreferrer">{fresh.replace(/^https?:\/\//, "")}</a>
          <CopyButton text={fresh} className="primary" label="Copy link" />
        </div>
      )}

      <section className="list">
        <h2>Your links</h2>
        {listError ? (
          <div className="list-error" role="alert">
            <p className="error">Couldn&rsquo;t load your links. {listError}</p>
            <button className="ghost" onClick={retry}>Try again</button>
          </div>
        ) : links === null ? (
          <LinksSkeleton />
        ) : links.length === 0 ? (
          <p className="empty">No links yet. Paste one above to create your first.</p>
        ) : (
          <ul>
            {links.map((l) => <LinkRow key={l.short_url} link={l} onDelete={remove} />)}
          </ul>
        )}
      </section>
    </main>
  );
}

function LinksSkeleton() {
  return (
    <div role="status">
      <span className="sr-only">Loading your links…</span>
      {[0, 1, 2].map((i) => (
        <div className="row skeleton" key={i} aria-hidden="true">
          <div className="main"><span className="bar w1" /><span className="bar w2" /></div>
        </div>
      ))}
    </div>
  );
}

function LinkRow({ link, onDelete }) {
  const [state, setState] = useState("idle"); // idle | confirm | deleting
  const [error, setError] = useState("");
  const short = SHORT_BASE + link.short_url;

  async function confirmDelete() {
    setState("deleting");
    setError("");
    try {
      await onDelete(link.short_url); // on success this row unmounts
    } catch (err) {
      setError(err.message);
      setState("idle");
    }
  }

  return (
    <li className={`row${state === "deleting" ? " deleting" : ""}`} aria-busy={state === "deleting"}>
      <div className="main">
        <a className="code" href={short} target="_blank" rel="noreferrer">{link.short_url}</a>
        <div className="long" title={link.long_url}>{link.long_url}</div>
        {error && <div className="row-error" role="alert">{error}</div>}
      </div>
      <span className="date">{fmtDate.format(new Date(link.created_at))}</span>
      <div className="actions">
        <CopyButton text={short} />
        {state === "idle" ? (
          <button className="ghost" onClick={() => setState("confirm")}>Delete</button>
        ) : (
          <button className="ghost danger" autoFocus disabled={state === "deleting"}
            onBlur={() => setState((s) => (s === "confirm" ? "idle" : s))}
            onClick={confirmDelete}>
            {state === "deleting" ? "Deleting…" : "Confirm delete"}
          </button>
        )}
      </div>
    </li>
  );
}

function CopyButton({ text, className = "ghost", label = "Copy" }) {
  const [result, setResult] = useState(null); // null | "ok" | "failed"

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setResult("ok");
    } catch {
      setResult("failed"); // clipboard blocked (e.g. insecure origin)
    }
    setTimeout(() => setResult(null), 1500);
  }

  return (
    <button className={className} onClick={copy}>
      {result === "ok" ? "Copied" : result === "failed" ? "Copy failed" : label}
    </button>
  );
}