// Episodes put in order by dragging (a series disc only). Dropping a
// title's section before or after another moves it, then the episodes are
// numbered again in the page's order, from the lowest number among them,
// within each season. A name filled in from TMDB belongs to its old
// number, so a renumbered episode's name is cleared and filled again from
// TMDB when the form is saved. Nothing is saved until Save is pressed.
(function () {
  "use strict";
  var list = document.querySelector("[data-series]");
  if (!list) return;
  var dragged = null;

  function episodes() {
    return Array.prototype.filter.call(list.querySelectorAll("section.title"), function (s) {
      var use = s.querySelector('input[type=radio][value="episode"]');
      return use && use.checked;
    });
  }

  function renumber() {
    var bySeason = {};
    episodes().forEach(function (s) {
      var season = s.querySelector('input[name^="season-"]').value;
      (bySeason[season] = bySeason[season] || []).push(s);
    });
    Object.keys(bySeason).forEach(function (season) {
      var group = bySeason[season];
      var next = Infinity;
      group.forEach(function (s) {
        var n = parseInt(s.querySelector('input[name^="first-"]').value, 10);
        if (n > 0 && n < next) next = n;
      });
      if (next === Infinity) next = 1;
      group.forEach(function (s) {
        var first = s.querySelector('input[name^="first-"]');
        var last = s.querySelector('input[name^="last-"]');
        var span = 0;
        var l = parseInt(last.value, 10), f = parseInt(first.value, 10);
        if (l > f) span = l - f;
        if (f !== next) {
          first.value = next;
          last.value = span ? next + span : "";
          s.querySelector('input[name^="name-"]').value = "";
        }
        next += span + 1;
      });
    });
  }

  list.querySelectorAll("section.title").forEach(function (s) {
    s.setAttribute("draggable", "true");
    s.addEventListener("dragstart", function (e) {
      dragged = s;
      e.dataTransfer.effectAllowed = "move";
      s.classList.add("dragging");
    });
    s.addEventListener("dragend", function () {
      s.classList.remove("dragging");
      dragged = null;
    });
    s.addEventListener("dragover", function (e) {
      if (dragged && dragged !== s) e.preventDefault();
    });
    s.addEventListener("drop", function (e) {
      e.preventDefault();
      if (!dragged || dragged === s) return;
      var r = s.getBoundingClientRect();
      var after = e.clientY > r.top + r.height / 2;
      s.parentNode.insertBefore(dragged, after ? s.nextSibling : s);
      renumber();
    });
  });
})();
