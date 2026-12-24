// Runs before the first paint, so a dark page never flashes white. A choice made in the app wins over the system.
(function () {
  var media = window.matchMedia('(prefers-color-scheme: dark)');
  function apply() {
    var saved = null;
    try { saved = localStorage.getItem('theme'); } catch (e) { /* storage blocked: follow the system */ }
    document.documentElement.dataset.theme = saved || (media.matches ? 'dark' : 'light');
  }
  apply();
  media.addEventListener('change', apply);
})();
