import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./index.css";
import { protectUnsavedText } from "./session";

protectUnsavedText();
createRoot(document.getElementById("root") as HTMLElement).render(<App />);
