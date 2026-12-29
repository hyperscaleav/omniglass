import { useNavigate } from "../lib/base";
import { pass } from "../lib/leave_guard";

// The re-homed addresses (#798, moved by #826 and #861): the bare /locations,
// /systems and /components URLs, the retired /fleet canvas and its list
// address all land on the outline, which holds every location, system and
// component. Only the index addresses moved; the :id routes still render
// their workspaces.
export default function FleetRedirect() {
  const navigate = useNavigate();
  // The person already answered for the move that brought them here (#4181).
  pass(() => navigate("/explore", { replace: true }));
  return null;
}
