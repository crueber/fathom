(function () {
  var THEME_KEY = 'fathom-site-theme';
  var root = document.documentElement;
  var mediaQuery = window.matchMedia ? window.matchMedia('(prefers-color-scheme: light)') : null;

  function resolveTheme(choice) {
    if (choice === 'system') {
      return mediaQuery && mediaQuery.matches ? 'light' : 'dark';
    }
    return choice === 'light' ? 'light' : 'dark';
  }

  function updateThemeButtons(choice) {
    var buttons = document.querySelectorAll('[data-theme-set]');
    buttons.forEach(function (btn) {
      var active = btn.getAttribute('data-theme-set') === choice;
      btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
  }

  function activateScreenTab(targetTheme, moveFocus) {
    var tabs = Array.prototype.slice.call(document.querySelectorAll('[role="tab"][data-screen-tab]'));
    var panels = Array.prototype.slice.call(document.querySelectorAll('[role="tabpanel"][data-screen-panel]'));
    if (!tabs.length || !panels.length) return;

    tabs.forEach(function (tab) {
      var isSelected = tab.getAttribute('data-screen-tab') === targetTheme;
      tab.setAttribute('aria-selected', isSelected ? 'true' : 'false');
      tab.tabIndex = isSelected ? 0 : -1;
      if (isSelected && moveFocus) {
        tab.focus();
      }
    });

    panels.forEach(function (panel) {
      var isMatch = panel.getAttribute('data-screen-panel') === targetTheme;
      if (isMatch) {
        panel.removeAttribute('hidden');
      } else {
        panel.setAttribute('hidden', '');
      }
    });
  }

  function applyTheme(choice, syncTabs) {
    var valid = choice === 'dark' || choice === 'light' || choice === 'system' ? choice : 'dark';
    var resolved = resolveTheme(valid);
    root.dataset.themeChoice = valid;
    root.dataset.theme = resolved;
    updateThemeButtons(valid);
    if (syncTabs) {
      activateScreenTab(resolved, false);
    }
  }

  function saveTheme(choice) {
    try {
      window.localStorage.setItem(THEME_KEY, choice);
    } catch (e) {
      // Ignore storage failures in restricted contexts.
    }
  }

  function initThemeSwitcher() {
    var initialChoice = root.dataset.themeChoice || 'dark';
    applyTheme(initialChoice, true);

    var buttons = document.querySelectorAll('[data-theme-set]');
    buttons.forEach(function (btn) {
      btn.addEventListener('click', function () {
        var next = btn.getAttribute('data-theme-set');
        saveTheme(next);
        applyTheme(next, true);
      });
    });

    if (mediaQuery) {
      var handleChange = function () {
        if (root.dataset.themeChoice === 'system') {
          applyTheme('system', true);
        }
      };
      if (typeof mediaQuery.addEventListener === 'function') {
        mediaQuery.addEventListener('change', handleChange);
      } else if (typeof mediaQuery.addListener === 'function') {
        mediaQuery.addListener(handleChange);
      }
    }
  }

  function initScreenTabs() {
    var tabs = Array.prototype.slice.call(document.querySelectorAll('[role="tab"][data-screen-tab]'));
    if (!tabs.length) return;

    tabs.forEach(function (tab, index) {
      tab.addEventListener('click', function () {
        activateScreenTab(tab.getAttribute('data-screen-tab'), false);
      });

      tab.addEventListener('keydown', function (event) {
        var nextIndex = null;
        if (event.key === 'ArrowRight') {
          nextIndex = (index + 1) % tabs.length;
        } else if (event.key === 'ArrowLeft') {
          nextIndex = (index - 1 + tabs.length) % tabs.length;
        } else if (event.key === 'Home') {
          nextIndex = 0;
        } else if (event.key === 'End') {
          nextIndex = tabs.length - 1;
        }
        if (nextIndex !== null) {
          event.preventDefault();
          activateScreenTab(tabs[nextIndex].getAttribute('data-screen-tab'), true);
        }
      });
    });
  }

  function copyText(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      var textarea = document.createElement('textarea');
      textarea.value = text;
      textarea.setAttribute('readonly', '');
      textarea.style.position = 'fixed';
      textarea.style.opacity = '0';
      document.body.appendChild(textarea);
      textarea.select();
      try {
        var ok = document.execCommand('copy');
        document.body.removeChild(textarea);
        if (ok) resolve();
        else reject(new Error('copy failed'));
      } catch (err) {
        document.body.removeChild(textarea);
        reject(err);
      }
    });
  }

  function initCopyButtons() {
    var buttons = document.querySelectorAll('[data-copy-target]');
    buttons.forEach(function (btn) {
      var defaultLabel = btn.textContent;
      var resetTimer = null;
      btn.addEventListener('click', function () {
        var targetId = btn.getAttribute('data-copy-target');
        var codeEl = targetId ? document.getElementById(targetId) : null;
        if (!codeEl) return;

        copyText(codeEl.textContent || '').then(
          function () {
            btn.textContent = 'Copied';
            btn.setAttribute('data-copied', 'true');
            if (resetTimer) window.clearTimeout(resetTimer);
            resetTimer = window.setTimeout(function () {
              btn.textContent = defaultLabel;
              btn.removeAttribute('data-copied');
            }, 1800);
          },
          function () {
            btn.textContent = 'Copy manually';
            if (resetTimer) window.clearTimeout(resetTimer);
            resetTimer = window.setTimeout(function () {
              btn.textContent = defaultLabel;
            }, 1800);
          }
        );
      });
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    initThemeSwitcher();
    initScreenTabs();
    initCopyButtons();
  });
})();
