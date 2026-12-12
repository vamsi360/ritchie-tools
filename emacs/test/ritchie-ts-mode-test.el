;;; ritchie-ts-mode-test.el --- ERT tests for ritchie-ts-mode -*- lexical-binding: t; -*-

(require 'ert)
(require 'ritchie-ts-mode)

(ert-deftest ritchie-ts-mode-auto-mode-alist ()
  (should (eq (cdr (assoc "\\.ri\\'" auto-mode-alist)) 'ritchie-ts-mode)))

(ert-deftest ritchie-ts-mode-project-root-detection ()
  (let* ((tmp (make-temp-file "ritchie-proj-" t))
         (sub (expand-file-name "stock" tmp))
         (manifest (expand-file-name "app.ritchie.toml" tmp)))
    (unwind-protect
        (progn
          (make-directory sub t)
          (with-temp-file manifest
            (insert "[modules]\nstock = \"stock\"\n"))
          (should (equal (file-truename (ritchie-project-root sub))
                         (file-truename (file-name-as-directory tmp)))))
      (delete-directory tmp t))))

(defvar ritchie-ts-mode-test--dir
  (file-name-directory (or load-file-name buffer-file-name)))

(ert-deftest ritchie-ts-mode-parses-catalog ()
  (skip-unless (treesit-ready-p 'ritchie t))
  (let ((catalog (expand-file-name "../../catalog.ri" ritchie-ts-mode-test--dir)))
    (with-temp-buffer
      (insert-file-contents catalog)
      (ritchie-ts-mode)
      (font-lock-ensure)
      (let ((root (treesit-buffer-root-node)))
        (should (equal (treesit-node-type root) "source_file"))
        (should-not (treesit-search-subtree root "ERROR" nil nil 10))))))

(provide 'ritchie-ts-mode-test)
;;; ritchie-ts-mode-test.el ends here
