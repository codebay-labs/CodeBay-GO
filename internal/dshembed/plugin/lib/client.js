window.__ModuleLoader__.load({
  id: "@codebay/dsh-embed",
  factory: (require) => {
    var module = { exports: {} };
    var exports = module.exports;

    // requestedTheme is the scheme CodeBay asked for through ?theme=, kept so a
    // DSH theme change cannot repaint the page into the other palette.
    var requestedTheme = null;

    function apply(ctx) {
      var params = new URLSearchParams(window.location.search);
      if (params.get("embed") !== "1") return;

      requestedTheme = params.get("theme");
      window.__CODEBAY_DSH__ = {
        isEmbedded: true,
        open: function (sessionID) { openSession(ctx, sessionID); },
        // setTheme is the app's entry point: CodeBay's palette decides while a
        // session is embedded, and appearance switches happen without a reload.
        setTheme: function (scheme) {
          requestedTheme = scheme;
          applyTheme(ctx, scheme);
        },
        newSession: function () {
          var el = document.querySelector('[data-sidebar-collapsed] [title="New session"], [data-sidebar-collapsed] [aria-label="New session"]');
          if (el) el.click();
        },
      };
      document.documentElement.classList.add("codebay-embed");
      if (requestedTheme === "dark" || requestedTheme === "light") {
        applyTheme(ctx, requestedTheme);
      }
      // DSH announces its own theme on theme/change (system appearance, the
      // settings page); the page must not follow it back into the other palette.
      try {
        ctx.on("theme/change", function () {
          if (requestedTheme) setTimeout(function () { applyTheme(ctx, requestedTheme); }, 0);
        });
      } catch (e) {}

      var style = document.createElement("style");
      style.textContent = [
        "html.codebay-embed{overflow:hidden!important}",
        "html.codebay-embed [data-sidebar-mask]{display:none!important}",
        // The layout gives a collapsed sidebar 56px for its icon rail on
        // Linux and Windows, and this page reports no platform, so the rail
        // would stay. Zero the track and take the column out of the frame:
        // the conversation then centers across the whole view.
        "html.codebay-embed [data-sidebar-collapsed]{grid-template-columns:0px minmax(0px,1fr) 0px!important}",
        "html.codebay-embed [data-sidebar-collapsed] > div:first-child{display:none!important}",
        'html.codebay-embed [data-sidebar-collapsed] > div:has(> div[data-slot="sidebar"]){display:none!important}',
        // The new-session hero carries a "预览版" badge beside its headline.
        // An embedded tab only ever shows an existing session, so the badge
        // means nothing here; it also flashes while the session opens.
        'html.codebay-embed [class*="previewBadge"]{display:none!important}',
      ].join("\n");
      document.head.appendChild(style);

      // The layout measures the viewport asynchronously, so the first tick may
      // still see an expanded sidebar; each retry is idempotent.
      collapse(ctx);
      setTimeout(function () { collapse(ctx); }, 300);
      setTimeout(function () { collapse(ctx); }, 900);

      var sid = params.get("session");
      if (sid) openSession(ctx, sid);
    }

    // applyTheme projects a scheme onto the document the way DSH's own theme
    // presenter does: root color-scheme and theme source, the body attribute the
    // token stylesheets key on, and the active definition's tokens. DSH reports
    // no platform here, so the app, not DSH's stored preference, owns this.
    function applyTheme(ctx, scheme) {
      if (scheme !== "dark" && scheme !== "light") return;
      var root = document.documentElement;
      root.classList.add("codebay-embed");
      root.dataset.codebayTheme = scheme;
      root.style.colorScheme = scheme;
      root.setAttribute("data-ds-theme-source", scheme);
      var body = document.body;
      if (!body) return;
      if (scheme === "dark") body.setAttribute("data-ds-dark-theme", "");
      else body.removeAttribute("data-ds-dark-theme");
      // Tokens the presenter wrote for the other scheme would beat the
      // stylesheet on inline specificity, so drop them before writing ours.
      var styles = body.style;
      for (var i = styles.length - 1; i >= 0; i--) {
        var name = styles[i];
        if (name.indexOf("--dsw-") === 0) styles.removeProperty(name);
      }
      try {
        var snapshot = ctx.theme.getTheme();
        var themes = snapshot && snapshot.themes ? snapshot.themes : [];
        for (var j = 0; j < themes.length; j++) {
          var definition = themes[j];
          if (!definition || definition.colorScheme !== scheme || !definition.tokens) continue;
          for (var token in definition.tokens) styles.setProperty(token, definition.tokens[token]);
        }
      } catch (e) {}
    }

    // sidebarCollapsed reads the frame's inline grid track: the layout writes
    // 0 (or the 56px rail width) there when the sidebar is closed, and the
    // expanded width otherwise. Toggling twice would open the sidebar again,
    // so every call asks the frame first.
    function sidebarCollapsed() {
      var frame = document.querySelector('[style*="grid-template-columns"]');
      if (!frame) return true;
      var first = (frame.style.gridTemplateColumns || "").trim().split(/\s+/)[0];
      var px = parseFloat(first);
      return !isFinite(px) || px < 100;
    }

    function collapse(ctx) {
      try {
        if (!sidebarCollapsed()) ctx.layout.toggleSidebar();
        if (ctx.layout.closeRightbar) ctx.layout.closeRightbar();
      } catch (e) {}
    }

    // The session catalog loads asynchronously, so opening too early throws
    // "sessions.retain: unknown session"; retry until it lands.
    function openSession(ctx, sid) {
      if (!sid) return;
      var tries = 0;
      (function attempt() {
        try {
          ctx.get("uiWorkspace").openSession(String(sid));
          try {
            var url = new URL(window.location.href);
            url.searchParams.set("embed", "1");
            url.searchParams.set("session", String(sid));
            window.history.replaceState(null, "", url.toString());
          } catch (e) {}
        } catch (e) {
          if (++tries < 40) setTimeout(attempt, 400);
        }
      })();
    }

    exports.inject = ["layout", "uiWorkspace", "theme"];
    exports.apply = apply;
    return module.exports;
  },
});
