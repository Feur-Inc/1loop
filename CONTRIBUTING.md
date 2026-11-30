# Contribuer : titres de PR et versions

Les versions de 1loop sortent toutes seules : à chaque push sur `dev` ou
`main`, la CI ([`ci.yml`](.github/workflows/ci.yml)) lance
[semantic-release](https://semantic-release.org), qui lit ce qui a été fusionné
depuis le dernier tag, choisit la version suivante, crée le tag (`v0.4.0-alpha.3`),
publie la release GitHub avec les téléchargements signés et écrit ses notes.
La configuration est dans [`.releaserc.yaml`](.releaserc.yaml).

| Branche   | Publie                         | Exemple          |
|-----------|--------------------------------|------------------|
| `dev`     | des alphas                     | `0.4.0-alpha.3`  |
| `main`    | des bêtas (plus tard : stable) | `0.4.0-beta.1`   |
| `release` | rien pour l'instant (voir plus bas) | `0.3.2`     |

## Le titre de la PR

Le titre d'une PR est ce que semantic-release lit pour elle : GitHub écrit le
message du merge commit `Merge pull request #N from …` suivi du titre. Il suit
[Conventional Commits](https://www.conventionalcommits.org/fr/) :

    type(portée): sujet

La vérification **Pull request title** le contrôle sur chaque PR
([`pr-title.yml`](.github/workflows/pr-title.yml)). La portée est facultative
et libre : `loopy`, `ui`, `android`, `agent`, `server`, `web`… ou plusieurs,
`loopy,agent`.

| Titre réel                                                              | Titre Conventional Commits |
|-------------------------------------------------------------------------|----------------------------|
| #734 Loopy: pictures pasted, dropped or picked reach the model; sent ones show | `feat(loopy): les images collées, déposées ou choisies arrivent au modèle` |
| #718 Phone: Usage as the desktop's: in the drawer, a tab per account   | `feat(android): l'usage comme sur le bureau, un onglet par compte` |
| #761 Prompt editor: no jump at each new line when expanded              | `fix(ui): l'éditeur agrandi ne saute plus à chaque nouvelle ligne` |
| #744 Loopy: quiet runs say nothing, "needs you" cards close…            | `fix(loopy): les exécutions sans rien à dire restent muettes` |
| #736 Browser: Chrome has 60 s to start, not chromedp's 20 (flaky CI test) | `fix(browser): Chrome a 60 s pour démarrer, pas 20` |
| #757 TODO check: going on is the rule…                                  | `fix(agent): la vérification des TODO continue par défaut` |
| cette PR                                                                | `ci: release automatique avec semantic-release` |

## Quelle version ?

| Le titre commence par                         | Version | Exemple après `0.4.2` |
|-----------------------------------------------|---------|-----------------------|
| `feat:`                                       | mineure | `0.5.0`               |
| `fix:`, `perf:`                               | patch   | `0.4.3`               |
| `refactor:`, `docs:`, `test:`, `build:`, `ci:`, `chore:`, `revert:` | aucune | pas de release |
| un `!` avant les `:` (`feat(server)!: …`), ou `BREAKING CHANGE:` dans la description | majeure | `1.0.0` |

Attention au `!` : même en `0.x`, il fait passer à `1.0.0`.

Sur `dev` et `main`, le numéro du dessus est celui de la prochaine version
stable, et le dernier chiffre compte les alphas ou les bêtas :
`0.4.0-alpha.1`, `0.4.0-alpha.2`… Un push qui n'apporte que des `chore`,
`docs`, `ci`… ne publie rien ; la CI vérifie et construit quand même.

## Fusionner

- **PR vers `dev` : « Create a merge commit »**, comme aujourd'hui. Seul le
  titre de la PR compte ; les commits de la branche peuvent être écrits
  librement. S'ils suivent eux aussi Conventional Commits, ils comptent aussi
  et apparaissent une deuxième fois dans les notes.
- Avec **« Squash and merge »**, le titre de la PR devient le message du commit,
  sauf pour une PR d'un seul commit : GitHub reprend alors le message de ce
  commit (réglage actuel du dépôt). Il faut le corriger à la main s'il ne suit
  pas le format.
- **`dev` → `main` : toujours un merge commit, jamais de squash**, pour que
  `main` garde chaque PR et que la bêta ait la bonne version et des notes
  complètes. Titre : `chore(release): bêta 0.4.0` ; `chore` ne compte pas
  pour la version.

## Une alpha, une bêta

- **Alpha** : fusionner dans `dev` une PR `feat` ou `fix`. Une fois les cinq
  builds réussis, la CI publie `v0.4.0-alpha.N` (prerelease), avec les
  téléchargements et l'image `ghcr.io/feur-inc/1loop-server:alpha` (et
  `:0.4.0-alpha.N`, `-slim`). Seules les trois dernières releases alpha restent
  sur GitHub ; leurs tags restent.
- **Bêta** : ouvrir la PR `dev` → `main` et la fusionner par merge commit. La
  CI publie `v0.4.0-beta.N`, image `:beta`.
- Les builds reçoivent la version par le fichier `VERSION`, que la CI remplit
  avant de construire (binaires Go avec `-ldflags`, `versionName` et
  `versionCode` Android, noms des paquets). Le `VERSION` du dépôt n'est plus
  mis à jour : il sert aux builds locaux et aux builds de PR
  (`0.3.2-alpha.199.a2e2d63`).

## La branche `release` et le passage de `main` en stable

semantic-release veut au moins une branche stable, et ignore celles qui
n'existent pas sur GitHub. Tant que `main` publie des bêtas, cette branche est
`release` : elle part de `v0.3.2` et personne n'y pousse.

    git push origin 'v0.3.2^{commit}:refs/heads/release'

Pour que `main` publie les versions stables, dans cet ordre :

1. Une PR vers `dev`, `chore(release): main publie les versions stables`, qui
   remplace dans `.releaserc.yaml` la ligne de `main` par `- main`.
2. Supprimer la branche `release` sur GitHub.
3. Fusionner `dev` dans `main` (merge commit) : la CI publie `v0.4.0`.
4. Fusionner `main` dans `dev`, pour que les alphas suivantes partent de
   `0.4.0` (`0.5.0-alpha.1`) et non plus de `0.3.2`.

Aujourd'hui, une version stable se publie encore avec `release.sh`
([docs/BUILD.md](docs/BUILD.md#publishing-a-release)) : APK signé avec la clé de
release, manifeste de mise à jour sur GitHub Pages. Avant l'étape 1, la CI
doit savoir le faire, sinon `release.sh` trouvera le tag `v0.4.0` déjà pris.
