// Loads tour.js when the first-run popup is present or a tour is running
// (sessionStorage rh.tour). The first [data-tour-start] click is held and
// replayed once tour.js has bound its handlers.
(function(){
  var SRC = '/static/js/tour.js';
  var loading = false;

  function running(){
    try { return sessionStorage.getItem('rh.tour') !== null; } catch (e) { return false; }
  }

  function load(done){
    if (loading) return;
    loading = true;
    document.removeEventListener('click', onClick, true);
    var s = document.createElement('script');
    s.src = SRC;
    if (done) s.onload = done;
    s.onerror = function(){
      loading = false;
      s.remove();
      document.addEventListener('click', onClick, true);
    };
    document.head.appendChild(s);
  }

  function onClick(e){
    var t = e.target;
    var starter = t && t.closest && t.closest('[data-tour-start]');
    if (!starter) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    load(function(){ starter.click(); });
  }

  function start(){
    if (document.getElementById('welcomeModal') || running()) load();
    else document.addEventListener('click', onClick, true);
  }

  // An idle page restored from the back-forward cache may have a tour saved
  // since it was left. Once tour.js is loading it handles its own restore.
  window.addEventListener('pageshow', function(e){
    if (e.persisted && !loading) start();
  });
  start();
})();
