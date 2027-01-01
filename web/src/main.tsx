import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./index.css";
import { protectUnsavedText, tellPresence } from "./session";

protectUnsavedText();
tellPresence();
createRoot(document.getElementById("root") as HTMLElement).render(<App />);
