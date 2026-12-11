(function () {
  try {
    var d = document.documentElement;
    var s = localStorage.getItem('kwg.panel.theme');
    d.dataset.theme = s === 'light' || s === 'dark' || s === 'auto' ? s : 'auto';
    var sk = localStorage.getItem('kwg.panel.skin');
    d.dataset.skin = sk === 'classic' ? 'classic' : 'kimi';
  } catch (_e) { /* ignore storage restrictions */ }
})();
