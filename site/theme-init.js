(function () {
  var key = 'fathom-site-theme';
  var root = document.documentElement;
  var choice = 'dark';
  try {
    var saved = window.localStorage.getItem(key);
    if (saved === 'dark' || saved === 'light' || saved === 'system') {
      choice = saved;
    }
  } catch (e) {
    choice = 'dark';
  }
  var resolved = choice;
  if (choice === 'system') {
    var prefersLight = window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches;
    resolved = prefersLight ? 'light' : 'dark';
  }
  root.dataset.themeChoice = choice;
  root.dataset.theme = resolved;
})();
