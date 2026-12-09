import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./tokens/theme.css";
import "./tokens/workbench.css";
import "./tokens/evidence.css";

createRoot(document.getElementById("root")!).render(<App />);
