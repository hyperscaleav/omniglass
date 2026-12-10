// The answer for a test's "/views:watch" route: the live stream opens and stays
// open with nothing on it, as a quiet server's would.
export const idleWatch = () => new Response(new ReadableStream(), { status: 200, headers: { "content-type": "text/event-stream" } });
