"use strict";
const { handOver } = require("./launcher");

// The acts the kernel asks of the application, because only this process can do
// them. relaunch and quit are a handover and arrive in that order, so arming
// the restart before ending is the sequence rather than a coincidence; show
// brings the window forward for a clicked toast, whose target names the
// conversation that click is about.
//
// Nothing is answered. Each is performed by ending or by showing, so an
// acknowledgement would have to come from a process on its way out.
function actHandler({ app, showWindow, onTarget = () => {}, log = () => {} }) {
  return (act) => {
    const name = typeof act === "string" ? act : act?.act;
    if (name === "show" || name === "relaunch" || name === "quit") log(`kernel act: ${name}`);
    if (name === "relaunch") {
      handOver();
      app.relaunch();
      return;
    }
    if (name === "quit") app.quit();
    if (name === "show") {
      showWindow();
      if (typeof act === "object" && act && typeof act.target === "string" && act.target) onTarget(act.target);
    }
  };
}

module.exports = { actHandler };
