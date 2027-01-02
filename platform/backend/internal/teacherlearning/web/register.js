// The registration form, made easier where JavaScript runs: schools are
// offered as the name is typed. Without it any name may be typed, and the
// server looks for the school itself.
(function () {
  'use strict';
  var form = document.getElementById('register-form');
  if (!form) {
    return;
  }
  var district = document.getElementById('district');
  var school = document.getElementById('school');
  var list = document.getElementById('schools');
  var timer = null;
  var asked = 0;

  function look() {
    clearTimeout(timer);
    timer = setTimeout(function () {
      var text = school.value.trim();
      if (!district.value || text.length < 2) {
        return;
      }
      var mine = ++asked;
      var request = new XMLHttpRequest();
      request.open('GET', form.getAttribute('data-schools') + '?district=' + encodeURIComponent(district.value) + '&q=' + encodeURIComponent(text));
      request.onload = function () {
        // An answer to what was typed before is late, and dropped.
        if (request.status !== 200 || mine !== asked) {
          return;
        }
        list.textContent = '';
        (JSON.parse(request.responseText).schools || []).forEach(function (name) {
          var option = document.createElement('option');
          option.value = name;
          list.appendChild(option);
        });
      };
      request.send();
    }, 200);
  }
  school.addEventListener('input', look);
  district.addEventListener('change', look);

  // One press sends one registration; a page brought back can send again.
  var button = document.getElementById('submit-button');
  form.addEventListener('submit', function () {
    button.disabled = true;
    button.textContent = 'Sending…';
  });
  window.addEventListener('pageshow', function () {
    button.disabled = false;
    button.textContent = 'Register';
  });

  var problems = document.getElementById('problems');
  if (problems) {
    problems.focus();
  }
})();
