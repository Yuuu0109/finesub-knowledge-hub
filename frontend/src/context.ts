import { inject, type Ref } from "vue";
import type { TeamInfo, User } from "./api";
export type AppContext = {
  user: Ref<User | null>;
  team: Ref<TeamInfo | null>;
  teams: Ref<TeamInfo[]>;
  leave: () => Promise<void>;
  manageTeams: () => void;
  refreshTeams: () => Promise<void>;
  people: Ref<User[]>;
  settings: Ref<any>;
  go: (page: string, id?: string, query?: string) => void;
  toast: (message: string, error?: boolean) => void;
  refresh: () => Promise<void>;
};
export const useApp = () => inject<AppContext>("app")!;
