export const tasks = [
  { title: "Invite", text: "Invite casey@example.test as a member with the Support access profile and no team." },
  { title: "Diagnose", member: true, text: "Which field can you change on ticket 42 in the ops tickets table?",
    choices: ["priority", "status", "private_note"], answer: "status" },
  { title: "Move", text: "Move Casey to Finance. Remove the Escalations review right, keep Casey on that team and save." },
  { title: "Delegate", member: true, text: "Let alex@example.test check only status on record 42 in ops tickets, twice at most, for one hour. Keep it read only." },
  { title: "Give temporary access", text: "Give Casey the Ticket status report for one hour and one use. Keep the profile unchanged." },
  { title: "Open", member: true, text: "Open your private report. What is the status?",
    choices: ["Pending", "Closed", "Open"], answer: "Pending" },
  { title: "Revoke", member: true, text: "Stop future checks by revoking your Follow ticket task." },
  { title: "Review", text: "Run a standing access review. Can you be certain user 23 never wrote to ops in the last 90 days?",
    choices: ["Yes, they never wrote", "No, coverage is incomplete", "They wrote yesterday"], answer: "No, coverage is incomplete" },
  { title: "Follow up", text: "Review Casey’s unused Ticket status permission. Ask whether it is still needed and record a reason. Keep access unchanged." },
  { title: "Request access", member: true, text: "You need one look at a report. Send the prepared request to your admin. When can you open it?",
    choices: ["As soon as I send it", "After the admin approves", "After the next profile change"], answer: "After the admin approves" },
  { title: "Decide in Inbox", text: "Casey needs to update one ticket during this shift. Decide whether this request matches that job. Who would gain write eligibility if approved?",
    choices: ["Only Casey", "Every current and future Support member", "The approving admin"], answer: "Every current and future Support member" },
  { title: "Check a bot", member: true, text: "In a new chat, which bot could save memories for you?",
    choices: ["Both bots", "Only Dispatch", "Only the primary bot", "Neither bot"], answer: "Only the primary bot" },
];

export function tasksFor(role) {
  if (role === "all") return tasks;
  if (role !== "admin" && role !== "member") throw Error("Unknown participant role");
  return tasks.filter(task => Boolean(task.member) === (role === "member"));
}

// Only the outcome and elapsed time leave the panel. Never keep typed input.
export function score(task, facts, answer, elapsed) {
  const outcome = facts.incorrect ? "wrong_action"
    : facts.stuck || !facts.saved ? "incomplete"
    : task.answer && task.answer !== answer ? "wrong_answer"
    : elapsed > 60000 ? "slow" : "pass";
  return { task: task.title, ms: Math.ceil(elapsed), outcome };
}
