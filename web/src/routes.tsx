import type { Component } from "solid-js";
import Login from "./pages/Login";
import Home from "./pages/Home";
import Explore from "./pages/Explore";
import FleetRedirect from "./pages/FleetRedirect";
import Locations from "./pages/Locations";
import Systems from "./pages/Systems";
import Components from "./pages/Components";
import Profile from "./pages/Profile";
import Subscriptions from "./pages/Subscriptions";
import Inbox from "./pages/Inbox";
import Approvals from "./pages/Approvals";
import Outposts from "./pages/Outposts";
import PlatformHealth from "./pages/PlatformHealth";
import PlatformCapacity from "./pages/PlatformCapacity";
import Simulation from "./pages/Simulation";
import Users from "./pages/Users";
import Roles from "./pages/Roles";
import Groups from "./pages/Groups";
import Secrets from "./pages/Secrets";
import Variables from "./pages/Variables";
import Metrics from "./pages/Metrics";
import Properties from "./pages/Properties";
import EventTypes from "./pages/EventTypes";
import CommandTypes from "./pages/CommandTypes";
import Notifications from "./pages/Notifications";
import NotificationTargets from "./pages/NotificationTargets";
import ActionRules from "./pages/ActionRules";
import CorrelationRules from "./pages/CorrelationRules";
import Rules from "./pages/Rules";
import CalcRules from "./pages/CalcRules";
import SeverityLevels from "./pages/SeverityLevels";
import Schedules from "./pages/Schedules";
import Tags from "./pages/Tags";
import CatalogOverview from "./pages/CatalogOverview";
import LocationTypes from "./pages/LocationTypes";
import ComponentTypes from "./pages/ComponentTypes";
import SystemTypes from "./pages/SystemTypes";
import SecretTypes from "./pages/SecretTypes";
import Standards from "./pages/Standards";
import Templates from "./pages/Templates";
import Vendors from "./pages/Vendors";
import Drivers from "./pages/Drivers";
import Products from "./pages/Products";
import Files from "./pages/Files";
import Alarms from "./pages/Alarms";
import Audit from "./pages/Audit";
import Settings from "./pages/Settings";
import OAuthConsent from "./pages/OAuthConsent";
import NotFound from "./pages/NotFound";

// The page catalog the route manifest resolves against: routes.tsx and the
// manifest (lib/routemanifest.ts, pure data) together are the router's source,
// and route-manifest-guard.test.ts pins that every manifest entry names a key
// here. Separate from index.tsx so tests can import the catalog without
// index.tsx's render side effect.
export const PAGES: Record<string, Component> = {
  Login,
  Home,
  Explore,
  FleetRedirect,
  Locations,
  Systems,
  Components,
  Profile,
  OAuthConsent,
  Subscriptions,
  Inbox,
  Approvals,
  Outposts,
  PlatformHealth,
  PlatformCapacity,
  Simulation,
  Users,
  Roles,
  Groups,
  Secrets,
  Variables,
  Metrics,
  Properties,
  EventTypes,
  CommandTypes,
  Notifications,
  NotificationTargets,
  ActionRules,
  CorrelationRules,
  Rules,
  CalcRules,
  SeverityLevels,
  Schedules,
  Tags,
  CatalogOverview,
  LocationTypes,
  ComponentTypes,
  SystemTypes,
  SecretTypes,
  Standards,
  Templates,
  Vendors,
  Drivers,
  Products,
  Files,
  Alarms,
  Audit,
  Settings,
  NotFound,
};
