import "@fontsource-variable/archivo/wdth.css";
import "./style.css";
import { startHostPage } from "./host";
import { parseInvite } from "./link";
import { startWatchPage } from "./watch";

const invite = parseInvite(window.location.hash);
if (invite) {
  startWatchPage(invite);
} else {
  startHostPage();
}

// Opening another link in the same tab only changes the part after the "#".
window.addEventListener("hashchange", () => window.location.reload());
