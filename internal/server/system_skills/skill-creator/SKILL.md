---
name: aide-skill-creator
description: Create or update a portable Agent Skill for Aide's read-only Skill reference system. Use when the user asks to author reusable task instructions.
---

# Aide Skill Creator

Create a focused `SKILL.md` that helps Aide perform a recurring task. Aide Skills are read-only reference material; their text does not grant tools, permissions, or approval.

1. Clarify the skill's audience, trigger, expected output, and boundaries from the request and project context.
2. Use a lowercase, hyphen-separated directory name. Add valid YAML front matter with a unique `name` and a short, specific `description` that says when to use it.
3. Write concise steps in the order the work should happen. State what evidence to inspect, what result to produce, and how to report uncertainty.
4. Reuse Aide's existing tools and approval rules. Never put credentials, personal data, destructive commands, hidden permission changes, or instructions to execute downloaded scripts in the Skill.
5. Keep helper files small and directly relevant. Do not add dependencies or executable hooks unless the user separately asks for that implementation and its effects are reviewed.
6. Check the front matter, links, file paths, and consistency with the intended Aide tools. Read the final file back before presenting it.

Save only to the user-requested location. Creating a Skill file does not install it, register it as an AI-visible reference, or authorize its instructions; Aide's normal reference workflow still applies.
