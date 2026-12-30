// A list that could not load says why and nothing about what is in it: no
// "none" line and no count, which only the server can say (#4398). One that
// loaded before keeps its rows, with the error. unread says a read failed and
// there is nothing to show from it.
export const unread = (error: unknown, rows: number): boolean => !!error && rows === 0;
